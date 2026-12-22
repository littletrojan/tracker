// Attachment transport: upload, list and download binary files bound to a ticket.
//
// This exists so a client that cannot touch the filesystem can still deposit
// files into the board's tree. Concretely: the portal sync runs on a different
// host (the only one that can reach the MDR portal) and pushes attachments here
// over the same HTTP connection it already uses for tickets.
//
// Uploads accept either multipart/form-data (so a browser form works unchanged)
// or a raw request body with ?name= (so a script needs no multipart encoder).
package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"tracker/internal/preview"
	"tracker/internal/store"
)

// errMissingName is returned for a raw-body upload that did not say what the
// file is called; there is nothing sensible to infer from an opaque byte stream.
var errMissingName = errors.New("name query parameter is required for a raw-body upload")

// maxUploadMemory is how much of a multipart upload is buffered in RAM before
// the rest spills to a temp file. Attachments can be large; buffering them
// whole would let a client balloon the server's memory.
const maxUploadMemory = 8 << 20 // 8 MiB

func (h *Handler) listAttachments(w http.ResponseWriter, r *http.Request) {
	out, err := h.store.ListAttachments(r.PathValue("slug"), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	slug, id := r.PathValue("slug"), r.PathValue("id")

	maxBytes := int64(store.DefaultMaxAttachmentBytes)
	if v := r.URL.Query().Get("max_bytes"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n <= store.DefaultMaxAttachmentBytes {
			maxBytes = n
		}
	}
	// Cap what we will read regardless of how the body is framed, so an oversized
	// upload is refused rather than streamed to disk and rejected afterwards.
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+1024)

	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt == "multipart/form-data" {
		if err := r.ParseMultipartForm(maxUploadMemory); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		file, fh, err := r.FormFile("file")
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		defer file.Close()
		name := r.URL.Query().Get("name")
		if name == "" {
			name = filepath.Base(fh.Filename)
		}
		a, err := h.store.CreateAttachment(slug, id, name, file, maxBytes)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, a)
		return
	}

	// Raw body: the filename must come from the query string.
	name := r.URL.Query().Get("name")
	if name == "" {
		writeErr(w, http.StatusBadRequest, errMissingName)
		return
	}
	a, err := h.store.CreateAttachment(slug, id, name, r.Body, maxBytes)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

// thumbSlots caps concurrent thumbnail generation. Two, because what this
// bounds is MEMORY rather than latency: each decode can reach the pixel budget,
// and a drawer's four tiles finishing in 140 ms instead of 70 is not a cost
// anyone can perceive.
var thumbSlots = make(chan struct{}, 2)

// wants reads a query flag as a BOOLEAN. `?inline=0` used to mean yes, because
// the test was only that the parameter was present. A bare `?inline` with no
// value still means yes, which is how flags read in a URL.
// (commit-review f450bf5-d1974f62)
func wants(r *http.Request, key string) bool {
	q := r.URL.Query()
	if !q.Has(key) {
		return false
	}
	v := q.Get(key)
	if v == "" {
		return true
	}
	b, err := strconv.ParseBool(v)
	return err == nil && b
}

// etagMatches implements the If-None-Match comparison we need: a comma list,
// `*`, and weak validators. Go exports no helper for this, and ServeContent's
// own check happens too late to save the decode.
func etagMatches(inm, etag string) bool {
	if inm == "" {
		return false
	}
	for _, cand := range strings.Split(inm, ",") {
		cand = strings.TrimSpace(cand)
		if cand == "*" {
			return true
		}
		if strings.TrimPrefix(cand, "W/") == strings.TrimPrefix(etag, "W/") {
			return true
		}
	}
	return false
}

// downloadAttachment serves one stored file. Three modes, and the DEFAULT is
// still the one that has always been here:
//
//	.../attachments/{name}            a download, exactly as before
//	.../attachments/{name}?inline=1   rendered in the page, IF the bytes allow it
//	.../attachments/{name}?thumb=1    a downscaled copy for the drawer's list
//
// The query says what the caller WANTS. The bytes decide what it gets: ?inline=1
// on an SVG or an HTML file falls back to the download, because what is
// dangerous is executing someone else's markup in the board's own origin and the
// board has no authentication. See internal/preview for the allowlist.
func (h *Handler) downloadAttachment(w http.ResponseWriter, r *http.Request) {
	f, err := h.store.OpenAttachment(r.PathValue("slug"), r.PathValue("id"), r.PathValue("name"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		writeStoreErr(w, err)
		return
	}

	// On EVERY response, including the plain download that worked before this
	// feature existed. Without it a browser may second-guess the Content-Type we
	// send and act on what it thinks it found instead.
	w.Header().Set("X-Content-Type-Options", "nosniff")

	head := make([]byte, 512)
	n, _ := f.Read(head)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		writeStoreErr(w, err)
		return
	}
	mediaType, inlineOK := preview.Sniff(head[:n])

	if wants(r, "thumb") {
		if !inlineOK || !preview.Thumbnailable(mediaType) {
			// 415, not 404: the file is there and this is a statement about the
			// format. The drawer reads it as "no tile for this one" and shows the
			// row without one, which is not an error state.
			writeErr(w, http.StatusUnsupportedMediaType, preview.ErrNotPreviewable)
			return
		}
		// The ETag is computed from the FILE, so it is known before any decode —
		// which is the point. It used to be set after Thumbnail returned, so a
		// reopened drawer paid the full decode and then saved only the bytes on
		// the wire. (commit-review f450bf5-d886c6bf)
		etag := fmt.Sprintf(`"thumb1-%d-%d"`, fi.Size(), fi.ModTime().UnixNano())
		w.Header().Set("Etag", etag)
		if etagMatches(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		// Bounded concurrency. This board binds 0.0.0.0 and has no
		// authentication, and a single decode can be ~120 MB at the pixel budget,
		// so "one goroutine per request" is an invitation. Requests queue rather
		// than fail: a tile takes ~70 ms and is cached afterwards.
		select {
		case thumbSlots <- struct{}{}:
			defer func() { <-thumbSlots }()
		case <-r.Context().Done():
			return
		}
		data, ct, err := preview.Thumbnail(f, preview.ThumbEdge)
		if err != nil {
			// A header asking for more pixels than we will decode lands here, and
			// is the same answer as an unreadable format: no tile.
			//
			// Drop the ETag first. It is set before the decode so a conditional
			// request can be answered without one, but it is the TILE's
			// validator and this response is not the tile.
			// (commit-review 8fd4e5c-5b9c2592)
			w.Header().Del("Etag")
			writeErr(w, http.StatusUnsupportedMediaType, err)
			return
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Disposition", "inline")
		http.ServeContent(w, r, "", fi.ModTime(), bytes.NewReader(data))
		return
	}

	disposition := "attachment"
	if inlineOK && wants(r, "inline") {
		disposition = "inline"
		// Set explicitly from the SNIFF, so the type sent is the type we checked.
		// Leaving it to ServeContent would type the response from the file
		// extension, which is the one thing that must never decide this.
		w.Header().Set("Content-Type", mediaType)
	}
	// FormatMediaType quotes and escapes the filename properly; the hand-built
	// header this replaces broke on a name containing a double quote.
	cd := mime.FormatMediaType(disposition, map[string]string{"filename": fi.Name()})
	if cd == "" {
		cd = disposition
	}
	w.Header().Set("Content-Disposition", cd)
	// The name is passed so a DOWNLOAD keeps the extension-derived Content-Type
	// it has always had. It cannot affect the inline case: ServeContent leaves
	// Content-Type alone once it is set, and the inline branch above sets it from
	// the sniff. So the extension still labels a download and still has no say
	// in what renders.
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}
