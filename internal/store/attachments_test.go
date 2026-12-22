package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

// newTestFeature creates a feature dir with one ticket and returns the slug and
// the ticket id, so attachment tests have something real to hang files off.
func newTestFeature(t *testing.T, s *Store, root string) (slug, ticketID string) {
	t.Helper()
	slug = "portal-issues"
	if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
	tk, err := s.Create(slug, "a ticket", "needs-triage", "medium")
	if err != nil {
		t.Fatalf("Create ticket: %v", err)
	}
	return slug, tk.ID
}

func TestSaveAndListAttachment(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)

	a, err := s.SaveAttachment(slug, id, "mail01.zip", strings.NewReader("PK\x03\x04payload"), 0)
	if err != nil {
		t.Fatalf("SaveAttachment: %v", err)
	}
	if a.Name != "mail01.zip" || a.Size != int64(len("PK\x03\x04payload")) {
		t.Fatalf("metadata wrong: %+v", a)
	}
	// The path must be inside the board tree, so the board's backup carries it.
	if !strings.HasPrefix(a.RelPath, filepath.Join(".scratch", slug, "attachments")) {
		t.Fatalf("attachment stored outside .scratch: %q", a.RelPath)
	}

	list, err := s.ListAttachments(slug, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "mail01.zip" {
		t.Fatalf("list wrong: %+v", list)
	}

	f, err := s.OpenAttachment(slug, id, "mail01.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	buf := make([]byte, 2)
	f.Read(buf)
	if string(buf) != "PK" {
		t.Fatalf("content mangled: %q", buf)
	}
}

// Re-running a sync must replace the file, not accumulate copies.
func TestSaveAttachmentIsIdempotent(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)

	for i := 0; i < 3; i++ {
		if _, err := s.SaveAttachment(slug, id, "x.zip", strings.NewReader("v2"), 0); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := s.ListAttachments(slug, id)
	if len(list) != 1 {
		t.Fatalf("want 1 file after 3 uploads, got %d: %+v", len(list), list)
	}
	if list[0].Size != 2 {
		t.Fatalf("file not replaced with latest content: %+v", list[0])
	}
}

// A traversing name would let an API caller write anywhere the server can reach.
func TestSaveAttachmentRejectsTraversal(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)

	// Refused outright: traversal attempts, empty/dot names, dotfiles.
	for _, name := range []string{"../../escape.txt", "a/../../b.txt", "..", ".", "", ".hidden"} {
		if _, err := s.SaveAttachment(slug, id, name, strings.NewReader("x"), 0); err == nil {
			t.Fatalf("name %q was accepted but should be rejected", name)
		}
	}
	// Accepted, with the benign directory prefix stripped.
	a, err := s.SaveAttachment(slug, id, "a/b.txt", strings.NewReader("x"), 0)
	if err != nil {
		t.Fatalf("benign prefix should be stripped, not rejected: %v", err)
	}
	if a.Name != "b.txt" {
		t.Fatalf("want b.txt, got %q", a.Name)
	}
	// Nothing should have escaped the feature dir.
	if _, err := os.Stat(filepath.Join(root, "escape.txt")); err == nil {
		t.Fatal("traversal wrote outside the tree")
	}
}

// A plain filename that merely arrives with a directory prefix is salvaged,
// because clients legitimately send "attachments/85/mail01.zip".
func TestSaveAttachmentStripsDirectoryPrefix(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)

	a, err := s.SaveAttachment(slug, id, `C:\Users\sheng\Downloads\mail01.zip`, strings.NewReader("x"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "mail01.zip" {
		t.Fatalf("name not reduced to a base name: %q", a.Name)
	}
}

// An oversized upload must fail loudly, not be silently truncated — a truncated
// zip that looks like a success is worse than no file at all.
func TestSaveAttachmentEnforcesSizeCap(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)

	_, err := s.SaveAttachment(slug, id, "big.bin", strings.NewReader(strings.Repeat("x", 100)), 10)
	if err == nil {
		t.Fatal("expected an error for an oversized upload")
	}
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid, got %v", err)
	}
	// And it must not leave a partial file behind.
	list, _ := s.ListAttachments(slug, id)
	if len(list) != 0 {
		t.Fatalf("partial file left behind: %+v", list)
	}
}

func TestAttachmentUnknownTicketOrFeature(t *testing.T) {
	s, root := newTestStore(t)
	slug, _ := newTestFeature(t, s, root)

	if _, err := s.SaveAttachment(slug, "99", "x.zip", strings.NewReader("x"), 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown ticket: want ErrNotFound, got %v", err)
	}
	if _, err := s.SaveAttachment("nope", "01", "x.zip", strings.NewReader("x"), 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown feature: want ErrNotFound, got %v", err)
	}
}

func TestListAttachmentsEmptyIsNotAnError(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)

	list, err := s.ListAttachments(slug, id)
	if err != nil {
		t.Fatalf("a ticket with no attachments should not error: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("want empty, got %+v", list)
	}
}

// Attachments are side data: adding one must not change the ticket's content
// hash, or an in-flight GUI edit would start failing with a spurious 409.
func TestAttachmentDoesNotChangeTicketVersion(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)

	before, err := s.GetTicket(slug, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveAttachment(slug, id, "x.zip", strings.NewReader("x"), 0); err != nil {
		t.Fatal(err)
	}
	after, err := s.GetTicket(slug, id)
	if err != nil {
		t.Fatal(err)
	}
	if before.Version != after.Version {
		t.Fatalf("attachment changed the ticket version %q -> %q; concurrent edits would 409",
			before.Version, after.Version)
	}
}

// An attachment must be as readable as the ticket it hangs off. They used to
// land 0600 (os.CreateTemp's mode, kept by the rename) while every ticket file
// is 0644 — fine while one user owns the tree, and a 500 on the first mirror or
// restore where the serving process is somebody else.
func TestSaveAttachmentIsAsReadableAsATicketFile(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)
	a, err := s.SaveAttachment(slug, id, "shot-1.png", strings.NewReader("\x89PNG\r\n\x1a\n"), 0)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(root, a.RelPath))
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o644 {
		t.Errorf("attachment mode = %o, want 644 to match the ticket files beside it", got)
	}
}

// F26-04: an upload from outside must never replace what is on the ticket.
func TestCreateAttachmentRefusesAnExistingNameAndKeepsTheOriginal(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)

	if _, err := s.CreateAttachment(slug, id, "shot-2.png", strings.NewReader("customer screenshot"), 0); err != nil {
		t.Fatal(err)
	}
	_, err := s.CreateAttachment(slug, id, "shot-2.png", strings.NewReader("a paste from a stale tab"), 0)
	if !errors.Is(err, ErrExists) {
		t.Fatalf("second create of the same name: err = %v, want ErrExists", err)
	}
	dir, _ := s.attachmentDir(slug, id)
	got, _ := os.ReadFile(filepath.Join(dir, "shot-2.png"))
	if string(got) != "customer screenshot" {
		t.Fatalf("the original was changed: %q", got)
	}
	// No temp file left behind by the refused upload.
	list, _ := s.ListAttachments(slug, id)
	if len(list) != 1 {
		t.Fatalf("want exactly the original, got %+v", list)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Fatalf("a refused upload left files behind: %v", ents)
	}
}

// Two uploads of one name at the same moment: exactly one may win. A
// check-then-rename would let both "see" a free name; the hard link cannot.
func TestCreateAttachmentConcurrentSameNameExactlyOneWins(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)

	const n = 16
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.CreateAttachment(slug, id, "shot-1.png", strings.NewReader(fmt.Sprint("upload ", i)), 0)
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	won, lost := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			won++
		case errors.Is(err, ErrExists):
			lost++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if won != 1 || lost != n-1 {
		t.Fatalf("won %d, refused %d; want 1 and %d", won, lost, n-1)
	}
}

// The replacing path is kept, for the board's own writers (the review report).
func TestSaveAttachmentStillReplacesForInternalWriters(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)
	s.CreateAttachment(slug, id, "review-01-abc.md", strings.NewReader("old"), 0)
	if _, err := s.SaveAttachment(slug, id, "review-01-abc.md", strings.NewReader("newer"), 0); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListAttachments(slug, id)
	if len(list) != 1 || list[0].Size != 5 {
		t.Fatalf("SaveAttachment no longer replaces: %+v", list)
	}
}

// On a filesystem without hard links, Link fails with EPERM/ENOTSUP rather than
// EEXIST. The exclusive save must still store a new name and still refuse a
// taken one, not turn every upload into a 500. (commit-review e256c16-c5dceb5c)
func TestCreateAttachmentFallsBackWhenHardLinksAreUnsupported(t *testing.T) {
	orig := linkFile
	linkFile = func(string, string) error { return &os.LinkError{Op: "link", Err: syscall.ENOTSUP} }
	t.Cleanup(func() { linkFile = orig })

	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)
	if _, err := s.CreateAttachment(slug, id, "shot-1.png", strings.NewReader("first"), 0); err != nil {
		t.Fatalf("fallback did not store a new name: %v", err)
	}
	_, err := s.CreateAttachment(slug, id, "shot-1.png", strings.NewReader("second"), 0)
	if !errors.Is(err, ErrExists) {
		t.Fatalf("fallback did not refuse a taken name: %v", err)
	}
	dir, _ := s.attachmentDir(slug, id)
	got, _ := os.ReadFile(filepath.Join(dir, "shot-1.png"))
	if string(got) != "first" {
		t.Fatalf("fallback replaced the original: %q", got)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Fatalf("fallback left temp files behind: %v", ents)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "shot-1.png")); fi.Mode().Perm() != 0o644 {
		t.Fatalf("fallback file mode %v, want 0644 like every other file", fi.Mode().Perm())
	}
}
