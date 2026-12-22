// Ticket attachments — binary files that belong to a ticket.
//
// They live at <root>/.scratch/<slug>/attachments/<ticket-id>/<name>, i.e. inside
// the same .scratch tree as the tickets themselves, so whatever backs up or syncs
// the board carries the files with it. The Go backend stays the sole writer: a
// client that cannot reach the filesystem (the portal sync runs on another host)
// can still deposit bytes through the API.
//
// Attachments are deliberately NOT part of a ticket's content hash. They are
// add-only side data; touching one must not invalidate an in-flight ticket edit
// or trigger a spurious 409.
package store

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"tracker/internal/preview"
)

// DefaultMaxAttachmentBytes caps a single upload. Portal attachments are support
// bundles and mail archives, so the ceiling is generous — but unbounded writes
// into .scratch would be a disk-fill waiting to happen, and this project has
// already lost a disk to a runaway writer once.
const DefaultMaxAttachmentBytes = 64 << 20 // 64 MiB

// Attachment describes one stored file.
//
// The last four fields are the preview labels, and every one of them is
// OMITTED when it does not apply. Absence is the usual absence on this board:
// no Kind means "not an image this board renders", never "unknown, try it and
// see". They are derived from the bytes on every read and are stored nowhere —
// the file is the only record, so there is nothing to keep in step.
type Attachment struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
	// RelPath is relative to the workspace root, so a ticket body can link to it
	// in a form that means the same thing on any machine holding the tree.
	RelPath string `json:"rel_path"`
	// Kind is "image" when the leading BYTES sniff as a raster the server will
	// serve inline. The file name is never consulted.
	Kind string `json:"kind,omitempty"`
	// Mime is the sniffed type, set only alongside Kind. It is the evidence for
	// the decision, which is why it travels with it.
	Mime string `json:"mime,omitempty"`
	// Thumb is true when the server can actually downscale that format. A
	// separate question from Kind: a WebP renders inline but has no thumbnail.
	Thumb bool `json:"thumb,omitempty"`
	// Width and Height come from the image header when it parses.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
}

// safeAttachmentName reduces a client-supplied filename to a single path
// element. Path traversal here would let an API caller write anywhere the server
// can reach, so this rejects rather than repairs anything suspicious.
func safeAttachmentName(name string) (string, error) {
	n := strings.TrimSpace(name)
	n = strings.ReplaceAll(n, "\\", "/")
	// A benign directory prefix is stripped ("attachments/85/mail01.zip" is a
	// reasonable thing for a client to send), but a ".." element is refused
	// outright rather than quietly repaired: filepath.Base would neutralise it,
	// yet a caller that sent one is either buggy or hostile and should hear so.
	for _, part := range strings.Split(n, "/") {
		if part == ".." {
			return "", fmt.Errorf("%w: attachment name %q traverses", ErrInvalid, name)
		}
	}
	// Drops any remaining directory component. path.Base, not filepath.Base,
	// so a name means the same on every OS: on Windows filepath.Base reads
	// "a:b.png" as drive a: and quietly answers "b.png". Backslashes are
	// already slashes by now, so nothing is lost on Windows either.
	n = path.Base(n)
	if n == "" || n == "." || n == ".." || strings.HasPrefix(n, ".") {
		return "", fmt.Errorf("%w: attachment name %q", ErrInvalid, name)
	}
	if strings.ContainsAny(n, "/\x00") {
		return "", fmt.Errorf("%w: attachment name %q", ErrInvalid, name)
	}
	if len(n) > 200 {
		return "", fmt.Errorf("%w: attachment name too long", ErrInvalid)
	}
	return n, nil
}

// portableNameProblem says why a safe attachment name cannot be stored on
// every filesystem a board travels to, or returns "" when it can.
//
// A board directory is synced between machines by git, and Windows refuses
// names that Linux accepts. One such file written on Linux and the board no
// longer checks out on Windows; written on Windows, the upload fails outright,
// or — for a ':' — succeeds wrongly, because NTFS reads "a:b" as an alternate
// data stream named b on a file named a, which then lists as an empty "a".
// Windows also drops a trailing dot or space, so the file would sit under a
// different name than the one a ticket body cites.
//
// The answer is a refusal, not a repair: names are cited in ticket bodies, so
// the board never renames silently (see CreateAttachment). It holds on every
// platform, because the point is the board, not the machine that wrote it.
// Reading is unaffected: a file stored before this check keeps working where
// its filesystem can hold it.
func portableNameProblem(n string) string {
	var bad []string
	seen := map[rune]bool{}
	for _, r := range n {
		if seen[r] {
			continue
		}
		switch {
		case r < 0x20:
			seen[r] = true
			bad = append(bad, "a control character")
		case strings.ContainsRune(`<>:"|?*`, r):
			seen[r] = true
			bad = append(bad, fmt.Sprintf("'%c'", r))
		}
	}
	if len(bad) > 0 {
		return "contains " + strings.Join(bad, ", ") + ", which Windows does not allow in a file name"
	}
	if strings.HasSuffix(n, ".") || strings.HasSuffix(n, " ") {
		return "ends in a dot or a space, which Windows drops from a file name"
	}
	return ""
}

// attachmentDir returns the directory for one ticket's attachments, verifying
// that the feature and the ticket actually exist first.
func (s *Store) attachmentDir(slug, ticketID string) (string, error) {
	dir, err := s.resolveFeatureDir(slug)
	if err != nil {
		return "", err
	}
	// Confirms the ticket exists; a typo must 404 rather than silently create a
	// directory for a ticket that will never be there.
	if _, err := s.pathForID(slug, ticketID); err != nil {
		return "", err
	}
	id, err := safeAttachmentName(ticketID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "attachments", id), nil
}

// ErrExists means an attachment of that name is already on the ticket and the
// caller asked not to replace it. The server answers 409 (F26-04).
var ErrExists = errors.New("an attachment with that name is already on this ticket")

// SaveAttachment stores r under the ticket, REPLACING a file of the same name.
// For the board's own writers that mean to overwrite: the code-review report for
// a re-reviewed commit. Uploads from outside go through CreateAttachment.
func (s *Store) SaveAttachment(slug, ticketID, name string, r io.Reader, maxBytes int64) (Attachment, error) {
	return s.saveAttachment(slug, ticketID, name, r, maxBytes, true)
}

// CreateAttachment stores r under the ticket only if no file of that name is
// there yet, and returns ErrExists otherwise, leaving the existing file intact.
//
// F26-04: a browser names a pasted screenshot from the list it last loaded, so a
// second tab (or a picked file that happens to share a name) used to replace a
// screenshot without a word — and the attachment directory is the only copy. The
// check is atomic (a hard link, which fails if the name exists), so two
// simultaneous uploads of one name cannot both win.
func (s *Store) CreateAttachment(slug, ticketID, name string, r io.Reader, maxBytes int64) (Attachment, error) {
	return s.saveAttachment(slug, ticketID, name, r, maxBytes, false)
}

// linkFile is os.Link, a variable so a test can stand in for a filesystem
// without hard links.
var linkFile = os.Link

// copyExclusive creates dst only if it does not exist (O_EXCL) and copies src
// into it. A failed copy removes the partial dst, so a half-written file never
// looks like a complete attachment.
func copyExclusive(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(dst)
		}
	}()
	_, err = io.Copy(out, in)
	return err
}

func (s *Store) saveAttachment(slug, ticketID, name string, r io.Reader, maxBytes int64, replace bool) (Attachment, error) {
	safe, err := safeAttachmentName(name)
	if err != nil {
		return Attachment{}, err
	}
	if why := portableNameProblem(safe); why != "" {
		return Attachment{}, fmt.Errorf("%w: attachment name %q %s — rename the file", ErrInvalid, safe, why)
	}
	dir, err := s.attachmentDir(slug, ticketID)
	if err != nil {
		return Attachment{}, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxAttachmentBytes
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Attachment{}, err
	}

	dst := filepath.Join(dir, safe)
	// Write to a temp file and rename, so a failed or oversized upload never
	// leaves a truncated file that looks like a complete attachment.
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return Attachment{}, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once renamed

	// LimitReader with one spare byte lets us detect "too big" rather than
	// silently truncating at the cap.
	n, err := io.Copy(tmp, io.LimitReader(r, maxBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Attachment{}, err
	}
	if n > maxBytes {
		return Attachment{}, fmt.Errorf("%w: attachment exceeds %d bytes", ErrInvalid, maxBytes)
	}
	// 0644, like every other file this store writes. os.CreateTemp makes 0600 and
	// the rename keeps it, so attachments have always landed stricter than the
	// ticket files beside them — a difference nobody chose. It costs nothing
	// today, where one user owns the tree, and breaks exactly once: a mirror or a
	// restore where the serving process is not the file's owner, and then the
	// tickets read fine while their attachments 500.
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return Attachment{}, err
	}
	if replace {
		if err := os.Rename(tmpName, dst); err != nil {
			return Attachment{}, err
		}
	} else {
		// link(2) refuses an existing target, atomically. The deferred Remove
		// then drops the temp name, leaving only dst.
		err := linkFile(tmpName, dst)
		switch {
		case err == nil:
		case errors.Is(err, fs.ErrExist):
			return Attachment{}, fmt.Errorf("%w: %q", ErrExists, safe)
		default:
			// No hard links here (some network, FUSE or FAT mounts answer EPERM
			// or ENOTSUP). Fall back to an exclusive create plus a copy: still
			// atomic about the NAME, which is the property that matters, at the
			// cost of a second write. (commit-review e256c16-c5dceb5c)
			if err := copyExclusive(tmpName, dst); err != nil {
				if errors.Is(err, fs.ErrExist) {
					return Attachment{}, fmt.Errorf("%w: %q", ErrExists, safe)
				}
				return Attachment{}, err
			}
		}
	}

	fi, err := os.Stat(dst)
	if err != nil {
		return Attachment{}, err
	}
	return s.describeAttachment(slug, dst, fi)
}

// ListAttachments returns the ticket's stored files, oldest name order.
func (s *Store) ListAttachments(slug, ticketID string) ([]Attachment, error) {
	dir, err := s.attachmentDir(slug, ticketID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if notExist(dir, err) {
		return []Attachment{}, nil // a ticket with no attachments is not an error
	}
	if err != nil {
		return nil, err
	}
	out := []Attachment{}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		a, err := s.describeAttachment(slug, filepath.Join(dir, e.Name()), fi)
		if err != nil {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// OpenAttachment opens one stored file for reading.
func (s *Store) OpenAttachment(slug, ticketID, name string) (*os.File, error) {
	safe, err := safeAttachmentName(name)
	if err != nil {
		return nil, err
	}
	dir, err := s.attachmentDir(slug, ticketID)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, safe)
	f, err := os.Open(path)
	// A name that fails portableNameProblem cannot be on disk on Windows, and
	// opening one there fails as a syntax error rather than "not found"; it is
	// still a request for a file that is not here, not a server failure.
	if err != nil && (notExist(path, err) || portableNameProblem(safe) != "") {
		return nil, fmt.Errorf("attachment %q: %w", name, ErrNotFound)
	}
	return f, err
}

func (s *Store) describeAttachment(slug, full string, fi os.FileInfo) (Attachment, error) {
	rel := full
	if _, ws, err := s.resolveFeature(slug); err == nil {
		if r, err := s.rootFor(ws); err == nil {
			if p, err := filepath.Rel(r.Path, full); err == nil {
				rel = p
			}
		}
	}
	a := Attachment{
		Name:     fi.Name(),
		Size:     fi.Size(),
		Modified: fi.ModTime().UTC().Format(time.RFC3339),
		// Forward slashes on every OS. A ticket body links to this path and
		// travels to other machines; filepath.Rel answers with backslashes on
		// Windows, which is a broken link everywhere else.
		RelPath: filepath.ToSlash(rel),
	}
	describePreview(&a, full)
	return a, nil
}

// describePreview fills in the preview labels, and is BEST EFFORT on purpose: a
// file it cannot open or cannot make sense of is still a real attachment and
// must still be listed. Every failure path here leaves the labels absent, which
// is exactly what "we will not render this" looks like.
//
// Cost is one 512-byte read per attachment. Only a file whose bytes sniff as a
// raster is read a second time for its header, so the 134 markdown review
// attachments on these boards cost a single short read each.
func describePreview(a *Attachment, full string) {
	f, err := os.Open(full)
	if err != nil {
		return
	}
	defer f.Close()
	head := make([]byte, 512)
	n, err := f.Read(head)
	if n <= 0 || (err != nil && n == 0) {
		return
	}
	mt, inline := preview.Sniff(head[:n])
	if !inline {
		return
	}
	a.Kind, a.Mime = "image", mt
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return
	}
	w, h, ok := preview.Dimensions(f)
	if !ok {
		return // an image we cannot measure is one we cannot downscale either
	}
	a.Width, a.Height = w, h
	// Thumb is the answer to "will ?thumb=1 actually work", not "is this format
	// one we handle" — so it has to ask the SAME budget question the thumbnailer
	// asks. It used to stop at the format, which meant a 40 Mpx PNG was listed
	// thumb:true, the drawer put an <img> on screen for it, the server answered
	// 415, and the reader got a broken-image icon where the honest "no preview"
	// tile belonged. (commit-review f450bf5-5a28ea2e)
	a.Thumb = preview.Thumbnailable(mt) && int64(w)*int64(h) <= preview.MaxThumbPixels
}
