package fixtures

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand/v2"
	"slices"
	"strings"
)

// ARWVariant selects a complete file or a specific incomplete/malformed shape.
type ARWVariant uint8

const (
	ValidARW ARWVariant = iota
	CorruptARW
	TruncatedARW
	EmptyTailARW
	NoPreviewARW
)

const rawSize = 96

var little = binary.LittleEndian

// SyntheticARW returns a small little-endian TIFF with Sony-like EXIF, an
// embedded JPEG and a Bayer RAW strip. It is for structural ingest tests, not
// a claim of proprietary Sony codec or MakerNote compatibility.
func SyntheticARW(seed uint64, variant ARWVariant) ([]byte, error) {
	random := rand.New(rand.NewPCG(seed, 0))
	pixels := make([]uint16, rawSize*rawSize)
	for i := range pixels {
		pixels[i] = uint16(256 + random.Uint32N(15000))
	}
	return encodeARW(pixels, 100, 0, variant)
}

type tiffEntry struct {
	tag, kind uint16
	count     uint32
	data      []byte
}

func short(tag uint16, v ...uint16) tiffEntry {
	var b []byte
	for _, x := range v {
		b = little.AppendUint16(b, x)
	}
	return tiffEntry{tag, 3, uint32(len(v)), b}
}
func long(tag uint16, v uint32) tiffEntry { return tiffEntry{tag, 4, 1, little.AppendUint32(nil, v)} }
func ascii(tag uint16, v string) tiffEntry {
	return tiffEntry{tag, 2, uint32(len(v) + 1), []byte(v + "\x00")}
}
func rational(tag uint16, a, b uint32) tiffEntry {
	return tiffEntry{tag, 5, 1, little.AppendUint32(little.AppendUint32(nil, a), b)}
}

// An IFD and its out-of-line fields occupy one contiguous, word-aligned block.
func encodeIFD(offset uint32, entries ...tiffEntry) []byte {
	slices.SortFunc(entries, func(a, b tiffEntry) int { return int(a.tag) - int(b.tag) })
	ifd := little.AppendUint16(nil, uint16(len(entries)))
	var extra []byte
	for _, e := range entries {
		ifd = little.AppendUint16(ifd, e.tag)
		ifd = little.AppendUint16(ifd, e.kind)
		ifd = little.AppendUint32(ifd, e.count)
		if len(e.data) <= 4 {
			var inline [4]byte
			copy(inline[:], e.data)
			ifd = append(ifd, inline[:]...)
		} else {
			ifd = little.AppendUint32(ifd, offset+uint32(6+12*len(entries)+len(extra)))
			extra = append(extra, e.data...)
			if len(extra)%2 != 0 {
				extra = append(extra, 0)
			}
		}
	}
	return append(little.AppendUint32(ifd, 0), extra...)
}

func encodeARW(pixels []uint16, shutterDenominator uint32, frame int, variant ARWVariant) ([]byte, error) {
	if variant > NoPreviewARW {
		return nil, fmt.Errorf("unknown ARW variant %d", variant)
	}
	var preview bytes.Buffer
	if variant != NoPreviewARW {
		img := image.NewGray(image.Rect(0, 0, rawSize, rawSize))
		for i, p := range pixels {
			img.Pix[i] = uint8(p >> 6)
		}
		if err := jpeg.Encode(&preview, img, nil); err != nil {
			return nil, err
		}
	}
	const ifd0 = 8
	root := func(exif, raw, jpeg uint32) []byte {
		entries := []tiffEntry{long(254, 1), long(256, rawSize), long(257, rawSize),
			ascii(271, "SONY"), ascii(272, "ILCE-7CM2"), short(274, 1), long(330, raw), long(34665, exif)}
		if variant != NoPreviewARW {
			entries = append(entries, short(259, 6), long(513, jpeg), long(514, uint32(preview.Len())))
		}
		return encodeIFD(ifd0, entries...)
	}
	exifOffset := uint32(ifd0 + len(root(0, 0, 0)))
	exif := encodeIFD(exifOffset, rational(33434, 1, shutterDenominator), rational(33437, 28, 10), short(34855, 100),
		ascii(36867, fmt.Sprintf("2026:01:02 03:04:%02d", frame)), ascii(36881, "+00:00"), rational(37386, 35, 1), ascii(42036, "Synthetic 35mm"))
	rawOffset := exifOffset + uint32(len(exif))
	strip := func(offset uint32) []byte {
		return encodeIFD(rawOffset, long(254, 0), long(256, rawSize), long(257, rawSize), short(258, 16),
			short(259, 1), short(262, 32803), long(273, offset), short(277, 1), long(278, rawSize), long(279, uint32(2*len(pixels))),
			short(33421, 2, 2), tiffEntry{33422, 1, 4, []byte{0, 1, 1, 2}})
	}
	previewOffset := rawOffset + uint32(len(strip(0)))
	previewEnd := previewOffset + uint32(preview.Len())
	stripOffset := (previewEnd + 1) &^ 1
	out := little.AppendUint32([]byte("II*\x00"), ifd0)
	out = append(out, root(exifOffset, rawOffset, previewOffset)...)
	out = append(out, exif...)
	out = append(out, strip(stripOffset)...)
	out = append(out, preview.Bytes()...)
	out = append(out, strings.Repeat("\x00", int(stripOffset-previewEnd))...)
	for _, p := range pixels {
		out = little.AppendUint16(out, p)
	}
	switch variant {
	case CorruptARW:
		out[0] = 'X'
	case TruncatedARW:
		out = out[:len(out)-64]
	case EmptyTailARW:
		clear(out[len(out)-512:])
	}
	return out, nil
}
