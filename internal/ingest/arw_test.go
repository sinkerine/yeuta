package ingest

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"

	"github.com/sinkerine/yeuta/tests/fixtures"
)

func TestInspectARWGenerated(t *testing.T) {
	for _, tc := range []struct {
		name             string
		variant          fixtures.ARWVariant
		invalid, missing bool
	}{
		{"valid", fixtures.ValidARW, false, false}, {"missing preview", fixtures.NoPreviewARW, false, true},
		{"corrupt", fixtures.CorruptARW, true, false}, {"truncated", fixtures.TruncatedARW, true, false},
		{"empty tail", fixtures.EmptyTailARW, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := fixtures.SyntheticARW(42, tc.variant)
			if err != nil {
				t.Fatal(err)
			}
			source := bytes.NewReader(data)
			info, err := InspectARW(source, int64(len(data)))
			if (err != nil) != tc.invalid {
				t.Fatalf("inspect: %+v, %v", info, err)
			}
			if tc.invalid {
				return
			}
			m := info.Metadata
			if m.CameraMake != "SONY" || m.CameraModel != "ILCE-7CM2" || m.LensName != "Synthetic 35mm" || m.ISO != 100 || m.Aperture != 2.8 || m.FocalMM != 35 || m.ShutterSeconds != 0.01 || m.CapturedAt == nil || m.Width != 96 || m.Height != 96 {
				t.Fatalf("metadata: %+v", m)
			}
			var dst bytes.Buffer
			err = WriteThumbnail(&dst, source, info, 64)
			if tc.missing {
				if !errors.Is(err, ErrNoPreview) {
					t.Fatalf("want no preview, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := jpeg.DecodeConfig(&dst)
			if err != nil || cfg.Width != 64 || cfg.Height != 64 {
				t.Fatalf("thumbnail: %+v, %v", cfg, err)
			}
		})
	}
}

func TestInspectARWPublic(t *testing.T) {
	for _, tc := range []struct {
		name, captured    string
		shutter, aperture float64
	}{
		{"ilce-7cm2-lossless-l.arw", "2023-10-02 18:19:39", .008, 8},
		{"ilce-7cm2-uncompressed.arw", "2023-10-02 18:18:37", .01, 7.1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var file *os.File
			var err error
			switch tc.name {
			case "ilce-7cm2-lossless-l.arw":
				file, err = os.Open("../../tests/fixtures/files/ilce-7cm2-lossless-l.arw")
			case "ilce-7cm2-uncompressed.arw":
				file, err = os.Open("../../tests/fixtures/files/ilce-7cm2-uncompressed.arw")
			default:
				t.Fatalf("unrecognized fixture %q", tc.name)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = file.Close() }()
			stat, err := file.Stat()
			if err != nil {
				t.Fatal(err)
			}
			info, err := InspectARW(file, stat.Size())
			if err != nil {
				t.Fatal(err)
			}
			m := info.Metadata
			if m.Width != 7008 || m.Height != 4672 || m.CameraModel != "ILCE-7CM2" || m.LensName != "FE 24-70mm F4 ZA OSS" || m.ISO != 100 || m.FocalMM != 24 || m.Aperture != tc.aperture || m.ShutterSeconds != tc.shutter || m.CapturedLocal != tc.captured || m.CapturedAt == nil || m.CapturedAt.UTC().Hour() != 16 {
				t.Fatalf("metadata disagrees with EXIF: %+v", m)
			}
			var dst bytes.Buffer
			if err := WriteThumbnail(&dst, file, info, 512); err != nil {
				t.Fatal(err)
			}
			cfg, err := jpeg.DecodeConfig(&dst)
			if err != nil || cfg.Width != 512 || cfg.Height != 342 {
				t.Fatalf("preview: %+v, %v", cfg, err)
			}
			if _, err := InspectARW(file, stat.Size()*9/10); err == nil {
				t.Fatal("accepted 90%-length ARW")
			}
		})
	}
}

func TestThumbnailOrientsEmbeddedPreview(t *testing.T) {
	im := image.NewGray(image.Rect(0, 0, 48, 32))
	for y := range 32 {
		for x := range 24 {
			im.SetGray(x, y, color.Gray{Y: 255})
		}
	}
	var preview, out bytes.Buffer
	if err := jpeg.Encode(&preview, im, nil); err != nil {
		t.Fatal(err)
	}
	info := ARW{orientation: 6, previews: []arwSpan{{0, int64(preview.Len())}}}
	if err := WriteThumbnail(&out, bytes.NewReader(preview.Bytes()), info, 48); err != nil {
		t.Fatal(err)
	}
	result, err := jpeg.Decode(&out)
	if err != nil {
		t.Fatal(err)
	}
	top, _, _, _ := result.At(16, 6).RGBA()
	bottom, _, _, _ := result.At(16, 42).RGBA()
	if result.Bounds().Size() != image.Pt(32, 48) || top < 60000 || bottom > 5000 {
		t.Fatalf("bad rotation: %v %d %d", result.Bounds(), top, bottom)
	}
}

func FuzzInspectARW(f *testing.F) {
	for _, variant := range []fixtures.ARWVariant{fixtures.ValidARW, fixtures.TruncatedARW, fixtures.NoPreviewARW} {
		data, err := fixtures.SyntheticARW(17, variant)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	f.Add([]byte("II*\x00\xff\xff\xff\xff"))
	f.Fuzz(func(t *testing.T, data []byte) { _, _ = InspectARW(bytes.NewReader(data), int64(len(data))) })
}

func TestInspectARWRejectsEmptyPreviewTail(t *testing.T) {
	data, err := fixtures.SyntheticARW(42, fixtures.ValidARW)
	if err != nil {
		t.Fatal(err)
	}
	info, err := InspectARW(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	preview := info.previews[0]
	end := preview.offset + preview.length
	clear(data[end-min(512, preview.length) : end])
	if _, err := InspectARW(bytes.NewReader(data), int64(len(data))); err == nil {
		t.Fatal("accepted an empty preview tail")
	}
}

func TestThumbnailReportsUnusablePreview(t *testing.T) {
	data, err := fixtures.SyntheticARW(42, fixtures.ValidARW)
	if err != nil {
		t.Fatal(err)
	}
	info, err := InspectARW(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	// Keep the declared TIFF extent complete but break the JPEG signature.
	data[info.previews[0].offset] = 0
	source := bytes.NewReader(data)
	info, err = InspectARW(source, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := WriteThumbnail(&out, source, info, 64); !errors.Is(err, ErrNoPreview) || out.Len() != 0 {
		t.Fatalf("unusable preview: %d bytes, %v", out.Len(), err)
	}
}

func TestWriteThumbnailChoosesSmallestCoveringPreview(t *testing.T) {
	var data bytes.Buffer
	info := ARW{}
	for i, edge := range []int{1600, 800, 2300, 1200} {
		im := image.NewGray(image.Rect(0, 0, edge, 16))
		for j := range im.Pix {
			im.Pix[j] = uint8(50 * i)
		}
		offset := data.Len()
		if err := jpeg.Encode(&data, im, nil); err != nil {
			t.Fatal(err)
		}
		info.previews = append(info.previews, arwSpan{offset: int64(offset), length: int64(data.Len() - offset)})
	}
	for _, test := range []struct {
		edge  int
		value uint8
	}{{1024, 150}, {3000, 100}, {500, 50}} {
		var out bytes.Buffer
		if err := WriteThumbnail(&out, bytes.NewReader(data.Bytes()), info, test.edge); err != nil {
			t.Fatal(err)
		}
		im, err := jpeg.Decode(&out)
		if err != nil {
			t.Fatal(err)
		}
		if got := color.GrayModel.Convert(im.At(0, 0)).(color.Gray).Y; got != test.value {
			t.Errorf("edge %d selected gray %d, want %d", test.edge, got, test.value)
		}
	}
}
