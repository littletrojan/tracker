package preview

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

// pngOf encodes a real PNG of the given size, with a transparent top-left
// quadrant so alpha handling is observable.
func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 && y < h/2 {
				m.Set(x, y, color.NRGBA{255, 0, 0, 0}) // transparent
			} else {
				m.Set(x, y, color.NRGBA{20, 120, 240, 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, m); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func jpegOf(t *testing.T, w, h int) []byte {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			m.Set(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 90, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, m, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gifOf(t *testing.T, w, h int) []byte {
	t.Helper()
	m := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.Black, color.White})
	var buf bytes.Buffer
	if err := gif.Encode(&buf, m, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// pngHeaderClaiming builds a PNG that is nothing but a signature and a valid
// IHDR declaring w x h. DecodeConfig reads only the IHDR, which is the whole
// point: a few dozen bytes can ask a decoder for gigabytes.
func pngHeaderClaiming(w, h uint32) []byte {
	var ihdr bytes.Buffer
	binary.Write(&ihdr, binary.BigEndian, w)
	binary.Write(&ihdr, binary.BigEndian, h)
	ihdr.Write([]byte{8, 6, 0, 0, 0}) // 8-bit, truecolour+alpha
	chunk := append([]byte("IHDR"), ihdr.Bytes()...)
	out := []byte("\x89PNG\r\n\x1a\n")
	out = binary.BigEndian.AppendUint32(out, uint32(ihdr.Len()))
	out = append(out, chunk...)
	out = binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(chunk))
	return out
}

// webpHeader is a RIFF/WEBP container head — enough for the sniffer, which is
// all we can do without a decoder.
func webpHeader() []byte {
	out := []byte("RIFF")
	out = binary.LittleEndian.AppendUint32(out, 1000)
	out = append(out, []byte("WEBPVP8 ")...)
	return append(out, make([]byte, 32)...)
}

func TestSniffAllowsTheFourRasters(t *testing.T) {
	cases := []struct {
		name string
		head []byte
		want string
	}{
		{"png", pngOf(t, 8, 8), "image/png"},
		{"jpeg", jpegOf(t, 8, 8), "image/jpeg"},
		{"gif", gifOf(t, 8, 8), "image/gif"},
		{"webp", webpHeader(), "image/webp"},
	}
	for _, c := range cases {
		mt, ok := Sniff(c.head)
		if !ok || mt != c.want {
			t.Errorf("%s: Sniff = %q,%v; want %q,true", c.name, mt, ok, c.want)
		}
	}
}

// THE SECURITY TEST. Every one of these is a plausible filename on this board,
// and not one of them may be served inline. The name is never consulted.
func TestSniffRefusesEverythingThatCouldExecute(t *testing.T) {
	cases := []struct{ name, body string }{
		{"shot-2.jpg holding an SVG", `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`},
		{"shot-3.png holding HTML", `<!doctype html><html><script>fetch("/api/features")</script>`},
		{"a bare script tag", `<script>alert(1)</script>`},
		{"an HTML comment first", "<!-- a screenshot, honest --><html><body>"},
		{"plain text", "just a note about the screenshot"},
		{"a PDF", "%PDF-1.7\n1 0 obj"},
		{"empty", ""},
	}
	for _, c := range cases {
		if mt, ok := Sniff([]byte(c.body)); ok {
			t.Errorf("%s: Sniff said inline for %q", c.name, mt)
		}
	}
}

func TestThumbnailableExcludesWebP(t *testing.T) {
	for _, mt := range []string{"image/jpeg", "image/png", "image/gif"} {
		if !Thumbnailable(mt) {
			t.Errorf("Thumbnailable(%q) = false", mt)
		}
	}
	// WebP sniffs as inline but cannot be downscaled — the two questions are
	// genuinely different and the list must not conflate them.
	if Thumbnailable("image/webp") {
		t.Error("Thumbnailable(image/webp) = true, but there is no stdlib WebP decoder")
	}
	if Thumbnailable("image/svg+xml") {
		t.Error("Thumbnailable(image/svg+xml) = true")
	}
}

func TestThumbnailFitsTheLongEdgeAndKeepsAspect(t *testing.T) {
	data, mt, err := Thumbnail(bytes.NewReader(pngOf(t, 800, 400)), 320)
	if err != nil {
		t.Fatalf("Thumbnail: %v", err)
	}
	if mt != "image/png" {
		t.Errorf("media type = %q, want image/png", mt)
	}
	m, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("the thumbnail does not decode: %v", err)
	}
	if got := m.Bounds().Size(); got.X != 320 || got.Y != 160 {
		t.Errorf("size = %v, want 320x160", got)
	}
	// The transparent quadrant must still be transparent: averaging
	// un-premultiplied colour would have bled red into it.
	if _, _, _, a := m.At(10, 10).RGBA(); a != 0 {
		t.Errorf("alpha at the transparent corner = %d, want 0", a)
	}
	if _, _, _, a := m.At(300, 150).RGBA(); a == 0 {
		t.Error("the opaque quadrant came back transparent")
	}
}

func TestThumbnailTallImagePinsTheHeight(t *testing.T) {
	data, _, err := Thumbnail(bytes.NewReader(pngOf(t, 200, 1000)), 320)
	if err != nil {
		t.Fatal(err)
	}
	m, _, _ := image.Decode(bytes.NewReader(data))
	if got := m.Bounds().Size(); got.X != 64 || got.Y != 320 {
		t.Errorf("size = %v, want 64x320", got)
	}
}

func TestThumbnailNeverUpscales(t *testing.T) {
	data, _, err := Thumbnail(bytes.NewReader(pngOf(t, 40, 20)), 320)
	if err != nil {
		t.Fatal(err)
	}
	m, _, _ := image.Decode(bytes.NewReader(data))
	if got := m.Bounds().Size(); got.X != 40 || got.Y != 20 {
		t.Errorf("size = %v, want 40x20 — a small image must not be blown up", got)
	}
}

func TestThumbnailKeepsJPEGAsJPEG(t *testing.T) {
	_, mt, err := Thumbnail(bytes.NewReader(jpegOf(t, 600, 600)), 320)
	if err != nil {
		t.Fatal(err)
	}
	if mt != "image/jpeg" {
		t.Errorf("media type = %q, want image/jpeg", mt)
	}
}

func TestThumbnailGIFBecomesPNG(t *testing.T) {
	_, mt, err := Thumbnail(bytes.NewReader(gifOf(t, 400, 400)), 320)
	if err != nil {
		t.Fatal(err)
	}
	if mt != "image/png" {
		t.Errorf("media type = %q, want image/png", mt)
	}
}

// The decompression-bomb guard: 30000x30000 is 900 Mpx, which is 3.6 GB of
// RGBA. It must be refused from the 45-byte header, before any decode.
func TestThumbnailRefusesAnAbsurdHeaderWithoutDecoding(t *testing.T) {
	_, _, err := Thumbnail(bytes.NewReader(pngHeaderClaiming(30000, 30000)), 320)
	if !errors.Is(err, ErrTooManyPixels) {
		t.Fatalf("err = %v, want ErrTooManyPixels", err)
	}
}

func TestThumbnailAtTheBudgetBoundary(t *testing.T) {
	// Just inside: the header passes, and the decode then fails for want of
	// pixel data — which proves the budget was not what refused it.
	_, _, err := Thumbnail(bytes.NewReader(pngHeaderClaiming(5000, 5000)), 320)
	if errors.Is(err, ErrTooManyPixels) {
		t.Fatalf("25 Mpx is under the %d budget but was refused as too large", MaxThumbPixels)
	}
	if !errors.Is(err, ErrNotPreviewable) {
		t.Fatalf("err = %v, want ErrNotPreviewable (truncated file)", err)
	}
}

func TestThumbnailRefusesNonImages(t *testing.T) {
	for _, body := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg"/>`,
		"%PDF-1.7\n",
		"plain text",
	} {
		if _, _, err := Thumbnail(bytes.NewReader([]byte(body)), 320); !errors.Is(err, ErrNotPreviewable) {
			t.Errorf("Thumbnail(%.20q) err = %v, want ErrNotPreviewable", body, err)
		}
	}
}

func TestDimensionsReadsTheHeaderOnly(t *testing.T) {
	w, h, ok := Dimensions(bytes.NewReader(pngHeaderClaiming(1280, 720)))
	if !ok || w != 1280 || h != 720 {
		t.Errorf("Dimensions = %d,%d,%v; want 1280,720,true", w, h, ok)
	}
	// WebP has no decoder, so there is no size to report. Absence here means
	// "not known", never "zero".
	if _, _, ok := Dimensions(bytes.NewReader(webpHeader())); ok {
		t.Error("Dimensions claimed to know a WebP's size")
	}
}
