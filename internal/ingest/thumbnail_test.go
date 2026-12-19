package ingest

import (
	"image"
	"image/color"
	"io"
	"os"
	"testing"
)

func TestOrientedThumbnailDownscaleSuppressesAliasing(t *testing.T) {
	source := image.NewGray(image.Rect(7, 11, 71, 43))
	for y := source.Rect.Min.Y; y < source.Rect.Max.Y; y++ {
		for x := source.Rect.Min.X; x < source.Rect.Max.X; x++ {
			if (x+y)%2 == 1 {
				source.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	for orientation := uint32(1); orientation <= 8; orientation++ {
		out := orientedThumbnail(source, orientation, 16)
		wantSize := image.Pt(16, 8)
		if orientation >= 5 {
			wantSize = image.Pt(8, 16)
		}
		if out.Rect.Size() != wantSize {
			t.Errorf("orientation %d: size %v, want %v", orientation, out.Rect.Size(), wantSize)
			continue
		}
		for y := 1; y < out.Rect.Dy()-1; y++ {
			for x := 1; x < out.Rect.Dx()-1; x++ {
				pixel := out.RGBAAt(x, y)
				if pixel.R < 120 || pixel.R > 136 || pixel.G != pixel.R || pixel.B != pixel.R || pixel.A != 255 {
					t.Fatalf("orientation %d: pixel (%d,%d) = %v, want middle gray", orientation, x, y, pixel)
				}
			}
		}
	}
}

func TestOrientedThumbnailEXIFTransforms(t *testing.T) {
	source := image.NewGray(image.Rect(7, 11, 10, 13))
	copy(source.Pix, []byte{10, 20, 30, 40, 50, 60})
	for i, want := range [][]uint8{
		{10, 20, 30, 40, 50, 60},
		{30, 20, 10, 60, 50, 40},
		{60, 50, 40, 30, 20, 10},
		{40, 50, 60, 10, 20, 30},
		{10, 40, 20, 50, 30, 60},
		{40, 10, 50, 20, 60, 30},
		{60, 30, 50, 20, 40, 10},
		{30, 60, 20, 50, 10, 40},
	} {
		result := orientedThumbnail(source, uint32(i+1), 8)
		wantSize := image.Pt(3, 2)
		if i >= 4 {
			wantSize = image.Pt(2, 3)
		}
		if result.Rect.Size() != wantSize {
			t.Fatalf("orientation %d: size %v, want %v", i+1, result.Rect.Size(), wantSize)
		}
		for j, gray := range want {
			if pixel := result.RGBAAt(j%wantSize.X, j/wantSize.X); pixel != (color.RGBA{R: gray, G: gray, B: gray, A: 255}) {
				t.Errorf("orientation %d pixel %d = %v, want gray %d", i+1, j, pixel, gray)
			}
		}
	}
}

func BenchmarkWriteThumbnailPublicARW(b *testing.B) {
	for _, name := range []string{"uncompressed", "lossless"} {
		b.Run(name, func(b *testing.B) {
			var file *os.File
			var err error
			if name == "uncompressed" {
				file, err = os.Open("../../tests/fixtures/files/ilce-7cm2-uncompressed.arw")
			} else {
				file, err = os.Open("../../tests/fixtures/files/ilce-7cm2-lossless-l.arw")
			}
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = file.Close() }()
			stat, err := file.Stat()
			if err != nil {
				b.Fatal(err)
			}
			info, err := InspectARWPreviews(file, stat.Size())
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := WriteThumbnail(io.Discard, file, info, 1024); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
