package ingest

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"slices"
)

// ErrNoPreview means the original has no usable embedded preview. Use a placeholder.
var ErrNoPreview = errors.New("no usable embedded ARW preview")

// WriteThumbnail writes an oriented JPEG from the embedded previews, preserving
// the preview's aspect ratio and never enlarging it.
func WriteThumbnail(dst io.Writer, source io.ReaderAt, info ARW, longEdge int) error {
	if longEdge < 1 || longEdge > 4096 {
		return errors.New("thumbnail long edge must be between 1 and 4096 pixels")
	}
	type candidate struct {
		arwSpan
		edge int
	}
	var candidates []candidate
	for _, span := range info.previews {
		if span.length > 32<<20 {
			continue
		}
		cfg, err := jpeg.DecodeConfig(io.NewSectionReader(source, span.offset, span.length))
		if err != nil || !thumbnailSizeAllowed(cfg) {
			continue
		}
		candidates = append(candidates, candidate{span, max(cfg.Width, cfg.Height)})
	}
	// Prefer the smallest preview large enough for the requested edge; otherwise
	// pick the largest available. A malformed JPEG can fall back to another preview.
	slices.SortStableFunc(candidates, func(a, b candidate) int {
		if a.edge >= longEdge && b.edge >= longEdge {
			return a.edge - b.edge
		}
		return b.edge - a.edge
	})
	for _, c := range candidates {
		// Decode a bounded snapshot so a file being rewritten cannot change
		// the dimensions between checking the JPEG header and decoding it.
		data := make([]byte, c.length)
		if _, err := io.ReadFull(io.NewSectionReader(source, c.offset, c.length), data); err != nil {
			continue
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || !thumbnailSizeAllowed(cfg) {
			continue
		}
		im, err := jpeg.Decode(bytes.NewReader(data))
		if err == nil {
			return jpeg.Encode(dst, orientedThumbnail(im, info.orientation, longEdge), &jpeg.Options{Quality: 85})
		}
	}
	return ErrNoPreview
}

func thumbnailSizeAllowed(cfg image.Config) bool {
	return cfg.Width > 0 && cfg.Height > 0 && int64(cfg.Width)*int64(cfg.Height) <= 40_000_000
}

func orientedThumbnail(src image.Image, orientation uint32, edge int) *image.RGBA {
	bounds := src.Bounds()
	sw, sh := bounds.Dx(), bounds.Dy()
	w, h := sw, sh
	if orientation >= 5 {
		w, h = h, w
	}
	longest := max(w, h)
	edge = min(longest, edge)
	dw, dh := max(1, (w*edge+longest/2)/longest), max(1, (h*edge+longest/2)/longest)
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		for x := range dw {
			u, v := x*w/dw, y*h/dh
			switch orientation {
			case 2:
				u = sw - 1 - u
			case 3:
				u, v = sw-1-u, sh-1-v
			case 4:
				v = sh - 1 - v
			case 5:
				u, v = v, u
			case 6:
				u, v = v, sh-1-u
			case 7:
				u, v = sw-1-v, sh-1-u
			case 8:
				u, v = sw-1-v, u
			}
			out.Set(x, y, src.At(bounds.Min.X+u, bounds.Min.Y+v))
		}
	}
	return out
}
