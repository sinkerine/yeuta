// Package ingest reads original files without decoding RAW pixels or modifying originals.
package ingest

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sinkerine/yeuta/api"
)

// ARW holds metadata and the locations of the embedded JPEGs in an inspected original.
type ARW struct {
	Metadata    api.PhotoMetadata
	orientation uint32
	previews    []arwSpan
}

type arwSpan struct{ offset, length int64 }

type tiffReader struct {
	file             io.ReaderAt
	size             int64
	order            binary.ByteOrder
	skipPayloadTails bool
}

type tiffValue struct {
	kind   uint16
	count  uint32
	offset int64
	inline [4]byte
}

const (
	maxIFDs     = 32
	maxEntries  = 512
	maxSegments = 4096
	maxPreviews = 32
)

var errInvalidTIFF = errors.New("invalid TIFF structure")
var errIncompleteTIFF = errors.New("incomplete TIFF data")

// InspectARW checks TIFF directories and data extents and extracts EXIF without
// decoding the RAW or previews. The caller separately checks settling by size and mtime.
func InspectARW(file io.ReaderAt, size int64) (ARW, error) {
	return inspectARW(file, size, false)
}

// InspectARWPreviews locates previews in a cataloged original without probing
// payload tails. The thumbnail decoder checks the chosen JPEG itself.
func InspectARWPreviews(file io.ReaderAt, size int64) (ARW, error) {
	return inspectARW(file, size, true)
}

func inspectARW(file io.ReaderAt, size int64, skipPayloadTails bool) (ARW, error) {
	t := tiffReader{file: file, size: size, skipPayloadTails: skipPayloadTails}
	result, err := t.inspect()
	if err != nil {
		return ARW{}, fmt.Errorf("inspect ARW: %w", err)
	}
	return result, nil
}

func (t *tiffReader) inside(offset, length int64) bool {
	return offset >= 0 && length >= 0 && length <= t.size && offset <= t.size-length
}

func (t *tiffReader) read(offset int64, dst []byte) error {
	if !t.inside(offset, int64(len(dst))) {
		return errIncompleteTIFF
	}
	n, err := t.file.ReadAt(dst, offset)
	if n == len(dst) && (err == nil || errors.Is(err, io.EOF)) {
		return nil
	}
	if err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func (t *tiffReader) inspect() (ARW, error) {
	var head [8]byte
	if err := t.read(0, head[:]); err != nil {
		return ARW{}, err
	}
	switch string(head[:2]) {
	case "II":
		t.order = binary.LittleEndian
	case "MM":
		t.order = binary.BigEndian
	default:
		return ARW{}, errInvalidTIFF
	}
	if t.order.Uint16(head[2:]) != 42 {
		return ARW{}, errInvalidTIFF
	}
	root := t.order.Uint32(head[4:])
	type directory struct {
		offset uint32
		exif   bool
	}
	pending := []directory{{offset: root}}
	seen := map[uint32]bool{root: true}
	enqueue := func(offset uint32, exif bool) error {
		if offset < 8 || len(seen) >= maxIFDs || seen[offset] {
			return errInvalidTIFF
		}
		seen[offset] = true
		pending = append(pending, directory{offset, exif})
		return nil
	}
	result := ARW{orientation: 1}
	var raw arwSpan
	for len(pending) > 0 {
		current := pending[0]
		pending = pending[1:]
		values, next, err := t.directory(current.offset)
		if err != nil {
			return ARW{}, err
		}
		if next != 0 {
			if err := enqueue(next, current.exif); err != nil {
				return ARW{}, err
			}
		}
		for _, tag := range []uint16{330, 34665} {
			if value, ok := values[tag]; ok {
				offsets, err := t.numbers(value, maxIFDs)
				if err != nil {
					return ARW{}, err
				}
				for _, offset := range offsets {
					if err := enqueue(offset, tag == 34665); err != nil {
						return ARW{}, err
					}
				}
			}
		}
		if current.offset == root {
			t.readCamera(values, &result)
		}
		if current.exif {
			t.readEXIF(values, &result.Metadata)
		}
		span, err := t.imageData(values, &result)
		if err != nil {
			return ARW{}, err
		}
		if span.end() > raw.end() {
			raw = span
		}
	}
	if raw.length == 0 {
		return ARW{}, fmt.Errorf("%w: no RAW data", errIncompleteTIFF)
	}
	// Check the declared RAW payload, not unrelated padding at physical EOF.
	if !t.skipPayloadTails {
		if err := t.checkTail(raw); err != nil {
			return ARW{}, fmt.Errorf("RAW data: %w", err)
		}
	}
	w, h := result.Metadata.Width, result.Metadata.Height
	if result.orientation >= 5 {
		w, h = h, w
	}
	switch {
	case w > h:
		result.Metadata.Orientation = "landscape"
	case h > w:
		result.Metadata.Orientation = "portrait"
	default:
		result.Metadata.Orientation = "square"
	}
	return result, nil
}

func (t *tiffReader) directory(offset uint32) (map[uint16]tiffValue, uint32, error) {
	var count [2]byte
	if offset < 8 {
		return nil, 0, errInvalidTIFF
	}
	if err := t.read(int64(offset), count[:]); err != nil {
		return nil, 0, err
	}
	n := int(t.order.Uint16(count[:]))
	if n > maxEntries {
		return nil, 0, errInvalidTIFF
	}
	data := make([]byte, 12*n+4)
	if err := t.read(int64(offset)+2, data); err != nil {
		return nil, 0, err
	}
	values := make(map[uint16]tiffValue, n)
	for i := range n {
		entry := data[12*i : 12*(i+1)]
		tag, kind := t.order.Uint16(entry), t.order.Uint16(entry[2:])
		count := t.order.Uint32(entry[4:])
		width := tiffWidth(kind)
		if width == 0 {
			continue
		}
		value := tiffValue{kind: kind, count: count, inline: [4]byte(entry[8:])}
		length := width * int64(count)
		if length > 4 {
			value.offset = int64(t.order.Uint32(entry[8:]))
			if value.offset < 8 {
				return nil, 0, errInvalidTIFF
			}
			if !t.inside(value.offset, length) {
				return nil, 0, errIncompleteTIFF
			}
		}
		if _, exists := values[tag]; exists {
			return nil, 0, errInvalidTIFF
		}
		values[tag] = value
	}
	return values, t.order.Uint32(data[12*n:]), nil
}

func tiffWidth(kind uint16) int64 {
	switch kind {
	case 1, 2, 6, 7:
		return 1
	case 3, 8:
		return 2
	case 4, 9, 11, 13:
		return 4
	case 5, 10, 12:
		return 8
	default:
		return 0
	}
}

func (t *tiffReader) data(v tiffValue, maxCount uint32) ([]byte, error) {
	if v.count == 0 || v.count > maxCount {
		return nil, errInvalidTIFF
	}
	n := tiffWidth(v.kind) * int64(v.count)
	if n <= 4 {
		return v.inline[:n], nil
	}
	data := make([]byte, n)
	return data, t.read(v.offset, data)
}

func (t *tiffReader) numbers(v tiffValue, limit uint32) ([]uint32, error) {
	if v.kind != 1 && v.kind != 3 && v.kind != 4 && v.kind != 13 {
		return nil, errInvalidTIFF
	}
	data, err := t.data(v, limit)
	if err != nil {
		return nil, err
	}
	values := make([]uint32, v.count)
	for i := range values {
		switch v.kind {
		case 1:
			values[i] = uint32(data[i])
		case 3:
			values[i] = uint32(t.order.Uint16(data[i*2:]))
		default:
			values[i] = t.order.Uint32(data[i*4:])
		}
	}
	return values, nil
}

func (t *tiffReader) number(v tiffValue) uint32 {
	data, err := t.numbers(v, 1)
	if err != nil {
		return 0
	}
	return data[0]
}

func (t *tiffReader) text(v tiffValue) string {
	if v.kind != 2 {
		return ""
	}
	data, err := t.data(v, 4096)
	if err != nil {
		return ""
	}
	text, _, _ := strings.Cut(string(data), "\x00")
	return strings.TrimSpace(strings.ToValidUTF8(text, string(utf8.RuneError)))
}

func (t *tiffReader) rational(v tiffValue) float64 {
	if v.kind != 5 {
		return 0
	}
	data, err := t.data(v, 1)
	if err != nil {
		return 0
	}
	denominator := t.order.Uint32(data[4:])
	if denominator == 0 {
		return 0
	}
	return float64(t.order.Uint32(data)) / float64(denominator)
}

func (t *tiffReader) readCamera(tags map[uint16]tiffValue, info *ARW) {
	info.Metadata.CameraMake = t.text(tags[271])
	info.Metadata.CameraModel = t.text(tags[272])
	if orientation := t.number(tags[274]); orientation >= 1 && orientation <= 8 {
		info.orientation = orientation
	}
}

func (t *tiffReader) readEXIF(tags map[uint16]tiffValue, m *api.PhotoMetadata) {
	m.LensName = t.text(tags[42036])
	m.ISO = int(t.number(tags[34855]))
	m.Aperture = t.rational(tags[33437])
	m.ShutterSeconds = t.rational(tags[33434])
	m.FocalMM = t.rational(tags[37386])
	const exifTime = "2006:01:02 15:04:05"
	local := t.text(tags[36867])
	if captured, err := time.Parse(exifTime, local); err == nil {
		m.CapturedLocal = captured.Format("2006-01-02 15:04:05")
		if offset := t.text(tags[36881]); offset != "" {
			if instant, err := time.Parse(exifTime+"-07:00", local+offset); err == nil {
				m.CapturedAt = &instant
			}
		}
	}
}

func (s arwSpan) end() int64 { return s.offset + s.length }

func (t *tiffReader) checkTail(span arwSpan) error {
	var tail [512]byte
	n := min(int64(len(tail)), span.length)
	if err := t.read(span.end()-n, tail[:n]); err != nil {
		return err
	}
	if tail == [512]byte{} {
		return fmt.Errorf("%w: empty data tail", errIncompleteTIFF)
	}
	return nil
}

func (t *tiffReader) imageData(tags map[uint16]tiffValue, info *ARW) (arwSpan, error) {
	// Sony encodes both strips and tiles for the lossless mode. Check every
	// extent; the maximal end of those ranges is the declared RAW end.
	raw := t.number(tags[262]) == 32803
	var last arwSpan
	for _, pair := range [][2]uint16{{273, 279}, {324, 325}, {513, 514}} {
		offsets, hasOffsets := tags[pair[0]]
		lengths, hasLengths := tags[pair[1]]
		if !hasOffsets && !hasLengths {
			continue
		}
		off, err := t.numbers(offsets, maxSegments)
		if err != nil {
			return arwSpan{}, err
		}
		size, err := t.numbers(lengths, maxSegments)
		if err != nil || len(off) != len(size) {
			return arwSpan{}, errInvalidTIFF
		}
		for i, offset := range off {
			span := arwSpan{int64(offset), int64(size[i])}
			if span.offset < 8 || span.length == 0 {
				return arwSpan{}, errInvalidTIFF
			}
			if !t.inside(span.offset, span.length) {
				return arwSpan{}, errIncompleteTIFF
			}
			if pair[0] == 513 || (!raw && len(off) == 1 && t.number(tags[259]) == 6) {
				if len(info.previews) >= maxPreviews {
					return arwSpan{}, errInvalidTIFF
				}
				if !t.skipPayloadTails {
					if err := t.checkTail(span); err != nil {
						return arwSpan{}, fmt.Errorf("embedded preview: %w", err)
					}
				}
				info.previews = append(info.previews, span)
			} else if raw && span.end() > last.end() {
				last = span
			}
		}
	}
	if last.length != 0 {
		w, h := t.number(tags[256]), t.number(tags[257])
		// DefaultCropSize describes the intended image, unlike the padded RAW IFD dimensions.
		if crop, err := t.numbers(tags[50720], 2); err == nil && len(crop) == 2 && crop[0] > 0 && crop[1] > 0 && crop[0] <= w && crop[1] <= h {
			w, h = crop[0], crop[1]
		}
		if w == 0 || h == 0 {
			return arwSpan{}, errInvalidTIFF
		}
		info.Metadata.Width, info.Metadata.Height = int(w), int(h)
	}
	return last, nil
}
