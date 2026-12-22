package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tracker/internal/store"
)

// put uploads raw bytes as an attachment on demo/01 the way a script does.
func put(t *testing.T, srv *httptest.Server, name string, body []byte) {
	t.Helper()
	req, _ := http.NewRequest("POST",
		srv.URL+"/api/features/demo/tickets/01/attachments?name="+name, bytes.NewReader(body))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("upload %s: %d %s", name, res.StatusCode, b)
	}
}

func samplePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			m.Set(x, y, color.RGBA{uint8(x), uint8(y), 10, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, m); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// pngHeaderOnly builds a PNG that is a signature and a valid IHDR and nothing
// else. DecodeConfig reads only the IHDR, which is exactly the point: a few
// dozen bytes can declare an image nobody should try to decode.
func pngHeaderOnly(w, h uint32) []byte {
	var ihdr bytes.Buffer
	binary.Write(&ihdr, binary.BigEndian, w)
	binary.Write(&ihdr, binary.BigEndian, h)
	ihdr.Write([]byte{8, 6, 0, 0, 0})
	chunk := append([]byte("IHDR"), ihdr.Bytes()...)
	out := []byte("\x89PNG\r\n\x1a\n")
	out = binary.BigEndian.AppendUint32(out, uint32(ihdr.Len()))
	out = append(out, chunk...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(chunk))
}

func get(t *testing.T, srv *httptest.Server, path string) *http.Response {
	t.Helper()
	res, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

const attBase = "/api/features/demo/tickets/01/attachments"

// The list is where the drawer learns what it has, so the labels have to be
// right there — fetching each file to find out would defeat the point.
func TestListLabelsImagesFromTheBytes(t *testing.T) {
	srv, _ := newTestServer(t)
	put(t, srv, "shot-1.png", samplePNG(t, 800, 400))
	put(t, srv, "notes.md", []byte("# not an image\n"))
	// Named .jpg, holding an SVG. This is the case the whole feature turns on.
	put(t, srv, "shot-2.jpg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`))

	var list []store.Attachment
	if err := json.NewDecoder(get(t, srv, attBase).Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	by := map[string]store.Attachment{}
	for _, a := range list {
		by[a.Name] = a
	}

	png := by["shot-1.png"]
	if png.Kind != "image" || png.Mime != "image/png" || !png.Thumb {
		t.Errorf("shot-1.png: kind=%q mime=%q thumb=%v; want image/image/png/true", png.Kind, png.Mime, png.Thumb)
	}
	if png.Width != 800 || png.Height != 400 {
		t.Errorf("shot-1.png: %dx%d, want 800x400", png.Width, png.Height)
	}
	// Absence, not a value: no labels at all rather than kind:"file".
	if md := by["notes.md"]; md.Kind != "" || md.Mime != "" || md.Thumb || md.Width != 0 {
		t.Errorf("notes.md should carry no preview labels, got %+v", md)
	}
	if svg := by["shot-2.jpg"]; svg.Kind != "" {
		t.Errorf("an SVG named .jpg was labelled %q — the name decided, not the bytes", svg.Kind)
	}
}

// The default route is untouched by this feature. Everything that downloaded
// before still downloads.
func TestDownloadStillDownloadsAndSaysNosniff(t *testing.T) {
	srv, _ := newTestServer(t)
	put(t, srv, "shot-1.png", samplePNG(t, 40, 40))
	res := get(t, srv, attBase+"/shot-1.png")
	if cd := res.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
		t.Errorf("Content-Disposition = %q, want attachment", cd)
	}
	if res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff missing on a plain download")
	}
}

func TestInlineServesARealImageInline(t *testing.T) {
	srv, _ := newTestServer(t)
	put(t, srv, "shot-1.png", samplePNG(t, 40, 40))
	res := get(t, srv, attBase+"/shot-1.png?inline=1")
	if cd := res.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "inline") {
		t.Errorf("Content-Disposition = %q, want inline", cd)
	}
	if ct := res.Header.Get("Content-Type"); ct != "image/png" {
		t.Errorf("Content-Type = %q, want image/png", ct)
	}
	if res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff missing on an inline image")
	}
}

// THE TEST THIS FEATURE EXISTS TO NOT BREAK. Asking for inline does not make it
// so; the bytes decide, and anything that could execute in the board's origin
// keeps downloading however it is named.
func TestInlineIsRefusedForAnythingThatCouldExecute(t *testing.T) {
	srv, _ := newTestServer(t)
	cases := []struct{ name, body string }{
		{"shot-2.jpg", `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`},
		{"shot-3.png", `<!doctype html><script>fetch("/api/features")</script>`},
		{"report.svg", `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`},
		{"page.html", `<html><body>hello`},
		{"notes.md", "# plain markdown"},
	}
	for _, c := range cases {
		put(t, srv, c.name, []byte(c.body))
		res := get(t, srv, attBase+"/"+c.name+"?inline=1")
		if cd := res.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
			t.Errorf("%s: Content-Disposition = %q, want attachment", c.name, cd)
		}
		if res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: nosniff missing", c.name)
		}
	}
}

func TestThumbIsADownscaledImage(t *testing.T) {
	srv, _ := newTestServer(t)
	full := samplePNG(t, 1600, 800)
	put(t, srv, "shot-1.png", full)
	res := get(t, srv, attBase+"/shot-1.png?thumb=1")
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	body, _ := io.ReadAll(res.Body)
	m, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("thumbnail does not decode: %v", err)
	}
	if got := m.Bounds().Size(); got.X != 320 || got.Y != 160 {
		t.Errorf("thumbnail is %v, want 320x160", got)
	}
	// The whole justification for the endpoint: a drawer that lists four
	// screenshots must not pull four full-size images.
	if len(body) >= len(full) {
		t.Errorf("thumbnail is %d bytes against a %d-byte original — it is not saving anything",
			len(body), len(full))
	}
	if res.Header.Get("Etag") == "" {
		t.Error("no ETag, so every drawer open regenerates the tile")
	}
}

func TestThumbRefusesWhatItCannotDownscale(t *testing.T) {
	srv, _ := newTestServer(t)
	put(t, srv, "notes.md", []byte("# not an image"))
	put(t, srv, "shot-2.jpg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
	for _, name := range []string{"notes.md", "shot-2.jpg"} {
		res := get(t, srv, attBase+"/"+name+"?thumb=1")
		if res.StatusCode != http.StatusUnsupportedMediaType {
			t.Errorf("%s: status %d, want 415", name, res.StatusCode)
		}
	}
}

// A WebP sniffs as an image and renders inline, but has no tile. The two
// answers differ and the API has to say so separately.
func TestWebPRendersInlineButHasNoThumb(t *testing.T) {
	srv, _ := newTestServer(t)
	webp := append([]byte("RIFF\x00\x04\x00\x00WEBPVP8 "), make([]byte, 64)...)
	put(t, srv, "shot-9.webp", webp)

	var list []store.Attachment
	json.NewDecoder(get(t, srv, attBase).Body).Decode(&list)
	for _, a := range list {
		if a.Name != "shot-9.webp" {
			continue
		}
		if a.Kind != "image" || a.Mime != "image/webp" {
			t.Errorf("kind=%q mime=%q, want image/image/webp", a.Kind, a.Mime)
		}
		if a.Thumb {
			t.Error("thumb=true for a WebP, but there is no stdlib WebP decoder")
		}
		if a.Width != 0 || a.Height != 0 {
			t.Errorf("claimed to know a WebP's size: %dx%d", a.Width, a.Height)
		}
	}
	if cd := get(t, srv, attBase+"/shot-9.webp?inline=1").Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "inline") {
		t.Errorf("Content-Disposition = %q, want inline", cd)
	}
	if st := get(t, srv, attBase+"/shot-9.webp?thumb=1").StatusCode; st != http.StatusUnsupportedMediaType {
		t.Errorf("?thumb=1 status %d, want 415", st)
	}
}

// A quote in a filename used to break the header it was interpolated into.
func TestDispositionSurvivesAQuoteInTheName(t *testing.T) {
	// Uploads refuse a quote now (it cannot be a file name on Windows), but a
	// board written before that may hold one, and serving it must still produce
	// a well-formed header. So the file is put on disk directly, as it would
	// arrive from such a board.
	if runtime.GOOS == "windows" {
		t.Skip(`Windows cannot hold a file named sh"ot.png; only a board written elsewhere has one`)
	}
	srv, root := newTestServer(t)
	dir := filepath.Join(root, ".scratch", "demo", "attachments", "01")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, `sh"ot.png`), samplePNG(t, 20, 20), 0o644); err != nil {
		t.Fatal(err)
	}
	res := get(t, srv, attBase+"/sh%22ot.png")
	cd := res.Header.Get("Content-Disposition")
	if !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, `\"`) {
		t.Errorf("Content-Disposition = %q, want the quote escaped", cd)
	}
}

// The mirror shows the images — that was the point of pushing them — and still
// refuses the upload, by method, before routing.
func TestMirrorShowsImagesAndRefusesUploads(t *testing.T) {
	rw, root := newTestServer(t)
	put(t, rw, "shot-1.png", samplePNG(t, 600, 300))
	rw.Close()
	ro := httptest.NewServer(NewWithOptions(store.New([]store.Root{{Name: "demo", Path: root}}), nil, true))
	t.Cleanup(ro.Close)

	if st := get(t, ro, attBase+"/shot-1.png?inline=1").StatusCode; st != 200 {
		t.Errorf("inline on the mirror: %d", st)
	}
	if st := get(t, ro, attBase+"/shot-1.png?thumb=1").StatusCode; st != 200 {
		t.Errorf("thumb on the mirror: %d", st)
	}
	req, _ := http.NewRequest("POST", ro.URL+attBase+"?name=new.png", bytes.NewReader(samplePNG(t, 10, 10)))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("upload to the mirror: %d, want 403", res.StatusCode)
	}
}

// --- commit-review f450bf5, four findings, each with the test it should have had ---

// f450bf5-5a28ea2e: `thumb` answers "will ?thumb=1 work", so it must ask the
// same pixel-budget question the thumbnailer asks. It used to stop at the
// format, and the drawer then put an <img> on screen that resolved to a 415.
func TestThumbIsFalseWhenTheImageIsTooBigToDownscale(t *testing.T) {
	srv, _ := newTestServer(t)
	// A real PNG header declaring 20000x20000 (400 Mpx) with no pixel data: it
	// is listed and sniffed like any image, and is far past the budget.
	put(t, srv, "huge.png", pngHeaderOnly(20000, 20000))

	var list []store.Attachment
	json.NewDecoder(get(t, srv, attBase).Body).Decode(&list)
	for _, a := range list {
		if a.Name != "huge.png" {
			continue
		}
		if a.Kind != "image" {
			t.Fatalf("kind = %q, want image", a.Kind)
		}
		if a.Thumb {
			t.Error("thumb=true for a 400 Mpx image the thumbnailer will refuse")
		}
	}
	// And the two answers agree.
	if st := get(t, srv, attBase+"/huge.png?thumb=1").StatusCode; st != http.StatusUnsupportedMediaType {
		t.Errorf("?thumb=1 status %d, want 415", st)
	}
}

// f450bf5-d886c6bf: a conditional request must be answered BEFORE the decode,
// not after, or every reopened drawer pays full price for a 304.
//
// PROVING THE SKIP took a second attempt. Asserting "no Content-Type on the
// 304" proves nothing — net/http deletes Content-Type on every 304 — so that
// version passed with the early check removed. This one occupies every decode
// slot first: from then on, anything that reaches the thumbnailer blocks, and
// only an answer given before the decode can come back at all.
func TestThumbAnswers304WithoutDecoding(t *testing.T) {
	srv, _ := newTestServer(t)
	put(t, srv, "shot-1.png", samplePNG(t, 1600, 900))
	etag := get(t, srv, attBase+"/shot-1.png?thumb=1").Header.Get("Etag")
	if etag == "" {
		t.Fatal("no ETag, so a reopened drawer regenerates every tile")
	}

	for i := 0; i < cap(thumbSlots); i++ {
		thumbSlots <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(thumbSlots); i++ {
			<-thumbSlots
		}
	}()

	ask := func(inm string) (*http.Response, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		t.Cleanup(cancel)
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+attBase+"/shot-1.png?thumb=1", nil)
		if inm != "" {
			req.Header.Set("If-None-Match", inm)
		}
		return http.DefaultClient.Do(req)
	}

	// A list, a weak validator and `*` are all legal in If-None-Match, and each
	// must be answered without touching the queue.
	for _, inm := range []string{etag, `"other", ` + etag, "W/" + etag, "*"} {
		res, err := ask(inm)
		if err != nil {
			t.Fatalf("If-None-Match %q blocked on the decode queue — the check runs after the decode: %v", inm, err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotModified {
			t.Errorf("If-None-Match %q: status %d, want 304", inm, res.StatusCode)
		}
	}

	// The other half of the proof, and the only test the slot cap has: with
	// every slot taken, a request that really does need a decode waits.
	if res, err := ask(""); err == nil {
		res.Body.Close()
		t.Errorf("an unconditional ?thumb=1 returned %d with every decode slot occupied — the cap is not bounding anything", res.StatusCode)
	}
}

// f450bf5-d1974f62: a query flag is a boolean. `?inline=0` used to mean yes.
func TestQueryFlagsAreBooleans(t *testing.T) {
	srv, _ := newTestServer(t)
	put(t, srv, "shot-1.png", samplePNG(t, 40, 40))
	cases := []struct{ q, wantDisposition string }{
		{"?inline=1", "inline"},
		{"?inline=true", "inline"},
		{"?inline", "inline"}, // a bare flag reads as yes, as flags do in a URL
		{"?inline=0", "attachment"},
		{"?inline=false", "attachment"},
		{"", "attachment"},
	}
	for _, c := range cases {
		cd := get(t, srv, attBase+"/shot-1.png"+c.q).Header.Get("Content-Disposition")
		if !strings.HasPrefix(cd, c.wantDisposition) {
			t.Errorf("%q: Content-Disposition = %q, want %s", c.q, cd, c.wantDisposition)
		}
	}
	if st := get(t, srv, attBase+"/shot-1.png?thumb=0").StatusCode; st != 200 {
		t.Errorf("?thumb=0 status %d", st)
	}
	if ct := get(t, srv, attBase+"/shot-1.png?thumb=0").Header.Get("Content-Disposition"); !strings.HasPrefix(ct, "attachment") {
		t.Error("?thumb=0 took the thumbnail branch")
	}
}

// f450bf5-5b9c2592: the ETag is set before the decode so a conditional request
// can be answered without one — but it is the TILE's validator, and a 415 is
// not the tile.
func TestThumbErrorCarriesNoTileValidator(t *testing.T) {
	srv, _ := newTestServer(t)
	put(t, srv, "huge.png", pngHeaderOnly(20000, 20000))
	res := get(t, srv, attBase+"/huge.png?thumb=1")
	if res.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("status %d, want 415", res.StatusCode)
	}
	if et := res.Header.Get("Etag"); et != "" {
		t.Errorf("415 carries the tile's ETag %s", et)
	}
}

// F26-04 over HTTP: a second upload of a name already on the ticket is a 409
// that names the problem, and the stored file is the first one, byte for byte.
func TestUploadOfAnExistingNameIs409AndKeepsTheOriginal(t *testing.T) {
	srv, root := newTestServer(t)
	put(t, srv, "shot-2.png", []byte("customer screenshot"))

	req, _ := http.NewRequest("POST",
		srv.URL+"/api/features/demo/tickets/01/attachments?name=shot-2.png", strings.NewReader("stale-tab paste"))
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("got %d %s, want 409", res.StatusCode, body)
	}
	if !strings.Contains(string(body), "already on this ticket") {
		t.Fatalf("the 409 does not say why: %s", body)
	}
	got, _ := os.ReadFile(filepath.Join(root, ".scratch", "demo", "attachments", "01", "shot-2.png"))
	if string(got) != "customer screenshot" {
		t.Fatalf("the original was replaced: %q", got)
	}
}

func TestUploadRefusesANameWindowsCannotHold(t *testing.T) {
	srv, _ := newTestServer(t)
	req, _ := http.NewRequest("POST", srv.URL+attBase+"?name=a%3Ab.png", bytes.NewReader([]byte("x")))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("upload a:b.png: %d %s, want 400", res.StatusCode, body)
	}
	if !strings.Contains(string(body), "Windows") || !strings.Contains(string(body), "rename the file") {
		t.Errorf("the refusal should say why and what to do: %s", body)
	}
	var list []store.Attachment
	json.NewDecoder(get(t, srv, attBase).Body).Decode(&list)
	if len(list) != 0 {
		t.Errorf("a refused upload left a file: %v", list)
	}
	// Asking for that name is a request for a file that is not here: 404, never 500.
	if got := get(t, srv, attBase+"/a%3Ab.png").StatusCode; got != http.StatusNotFound {
		t.Errorf("GET a:b.png = %d, want 404", got)
	}
}
