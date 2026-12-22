// Package preview decides which stored attachment bytes a browser may be shown
// directly, and renders the small copies the ticket drawer lists.
//
// WHY A PACKAGE OF ITS OWN. Two callers need the same answer and must not each
// keep a copy: the store, which labels an attachment in the list it returns, and
// the HTTP layer, which decides the Content-Disposition. A second copy of "which
// types are safe inline" is how one of them ends up the permissive one.
//
// THE RULE: THE BYTES DECIDE, NEVER THE NAME. An attachment here arrives from a
// LINE user by way of the chat relay, possibly forwarded from a customer, so a file
// called shot-2.jpg holding `<svg onload=...>` is a thing that can happen. Only
// four raster types may render inline; an SVG or an HTML file is not one of them
// whatever it is called, because those execute in the board's own origin and the
// board has no authentication.
package preview

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // decode only: a GIF thumbnail is its first frame
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"strings"
)

// ThumbEdge is the long edge of a generated thumbnail, in pixels. Fixed rather
// than a request parameter: one size keeps the browser cache from fragmenting
// and keeps the server the one deciding how much work an anonymous GET can ask
// for.
const ThumbEdge = 320

// MaxThumbPixels caps what the thumbnailer will DECODE, measured from the
// header before any pixels are read.
//
// A 40-byte PNG header can declare 30000x30000 and ask the decoder for 3.6 GB.
// Refusing on the header costs nothing; refusing after the allocation is too
// late. The budget is far above anything real — a 4K screenshot is 8.3 Mpx — so
// in practice this only ever fires on something hostile or broken.
const MaxThumbPixels = 30_000_000

var (
	// ErrNotPreviewable means the bytes are not a raster this board renders.
	ErrNotPreviewable = errors.New("not an image type this board renders inline")
	// ErrTooManyPixels means the header declared more pixels than we will decode.
	ErrTooManyPixels = errors.New("image header declares more pixels than the thumbnailer will decode")
)

// inlineTypes is the allowlist, and it is an ALLOWLIST on purpose: a blocklist
// of dangerous types is a bet that nobody invents a new one.
var inlineTypes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/gif":  true,
	"image/webp": true,
}

// Sniff reports the media type of a file's leading bytes, and whether it is one
// this board will serve inline. Pass the first 512 bytes; fewer is fine.
//
// http.DetectContentType is the same magic-number table net/http itself uses, so
// what we allow inline cannot drift from what the transport believes it is
// sending.
func Sniff(head []byte) (mediaType string, inline bool) {
	if len(head) == 0 {
		return "", false
	}
	mt := http.DetectContentType(head)
	// Text types come back with parameters ("text/plain; charset=utf-8"). The
	// rasters come back bare today; trimming anyway means a future stdlib change
	// cannot quietly drop one out of the allowlist.
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = strings.TrimSpace(mt[:i])
	}
	return mt, inlineTypes[mt]
}

// Thumbnailable reports whether a sniffed type can be downscaled here.
//
// WebP cannot: the standard library has no WebP decoder, and this repo has no
// dependencies at all (go.mod is three lines). A WebP still renders full size on
// a click — it just has no tile. If WebP screenshots start arriving in volume,
// that is the moment to weigh a dependency against it.
func Thumbnailable(mediaType string) bool {
	switch mediaType {
	case "image/jpeg", "image/png", "image/gif":
		return true
	}
	return false
}

// Dimensions reads the image header only, never the pixels. ok is false for a
// type the standard library cannot decode (WebP) or a header it cannot parse —
// absence of a size is not a claim that the image is empty.
func Dimensions(r io.Reader) (w, h int, ok bool) {
	cfg, _, err := image.DecodeConfig(r)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}

// Thumbnail downscales an image so its long edge is at most maxEdge, returning
// the encoded bytes and their media type. rs must be positioned at the start.
//
// The source format chooses the output format: a JPEG stays a JPEG (a photo or
// a screenshot re-encodes small), and a PNG or GIF becomes a PNG so that
// transparency survives and so that flat screenshot colour stays sharp.
func Thumbnail(rs io.ReadSeeker, maxEdge int) (data []byte, mediaType string, err error) {
	cfg, format, err := image.DecodeConfig(rs)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrNotPreviewable, err)
	}
	if px := int64(cfg.Width) * int64(cfg.Height); px > MaxThumbPixels {
		return nil, "", fmt.Errorf("%w: %dx%d", ErrTooManyPixels, cfg.Width, cfg.Height)
	}
	if _, err := rs.Seek(0, io.SeekStart); err != nil {
		return nil, "", err
	}
	src, _, err := image.Decode(rs)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrNotPreviewable, err)
	}

	b := src.Bounds()
	tw, th := fit(b.Dx(), b.Dy(), maxEdge)
	dst := downscale(src, tw, th)

	var buf bytes.Buffer
	if format == "jpeg" {
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 80}); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/jpeg", nil
	}
	if err := png.Encode(&buf, dst); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/png", nil
}

// fit scales w,h so the long edge is at most maxEdge. It never upscales — a
// 60px icon blown up to 320 would claim detail that is not there — and never
// collapses an edge to zero on an extreme aspect ratio.
func fit(w, h, maxEdge int) (int, int) {
	if maxEdge <= 0 || (w <= maxEdge && h <= maxEdge) {
		return w, h
	}
	if w >= h {
		return maxEdge, max(1, h*maxEdge/w)
	}
	return max(1, w*maxEdge/h), maxEdge
}

// downscale averages each destination pixel over the block of source pixels it
// covers — a box filter. It is the cheapest filter that does not alias text into
// mush, which is what matters here because almost every image on this board is a
// screenshot of text.
//
// At().RGBA() returns ALPHA-PREMULTIPLIED values, and that is exactly what makes
// a plain average correct: averaging un-premultiplied colour lets a fully
// transparent pixel's colour bleed into its visible neighbours.
//
// It is also per-pixel interface calls, so it is not fast. MaxThumbPixels is
// what bounds the cost; at a 4K screenshot it is a few hundred milliseconds,
// once, and the browser then caches the result.
func downscale(src image.Image, tw, th int) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		sy0 := b.Min.Y + y*b.Dy()/th
		sy1 := b.Min.Y + (y+1)*b.Dy()/th
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for x := 0; x < tw; x++ {
			sx0 := b.Min.X + x*b.Dx()/tw
			sx1 := b.Min.X + (x+1)*b.Dx()/tw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			var sr, sg, sb, sa uint64
			n := uint64((sx1 - sx0) * (sy1 - sy0))
			for sy := sy0; sy < sy1; sy++ {
				for sx := sx0; sx < sx1; sx++ {
					pr, pg, pb, pa := src.At(sx, sy).RGBA()
					sr += uint64(pr)
					sg += uint64(pg)
					sb += uint64(pb)
					sa += uint64(pa)
				}
			}
			// Two divisions: /n for the average, /257 to bring a 16-bit channel
			// down to the 8 bits image.RGBA stores.
			i := dst.PixOffset(x, y)
			dst.Pix[i+0] = uint8(sr / n / 257)
			dst.Pix[i+1] = uint8(sg / n / 257)
			dst.Pix[i+2] = uint8(sb / n / 257)
			dst.Pix[i+3] = uint8(sa / n / 257)
		}
	}
	return dst
}
