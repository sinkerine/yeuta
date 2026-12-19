//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type ocrWord struct {
	Text    string
	X, Y    int
	W, H    int
	LineKey string
}

type ocrResult struct {
	Words    []ocrWord
	Text     string
	Duration time.Duration
}

func cropImage(src image.Image, rect image.Rectangle) image.Image {
	b := src.Bounds()
	r := rect.Intersect(b)
	if r.Empty() {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), src, r.Min, draw.Src)
	return dst
}

func upscaleImage(src image.Image, factor int) *image.RGBA {
	if factor <= 1 {
		b := src.Bounds()
		dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
		return dst
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	// Convert to RGBA once for fast direct slice access.
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	dst := image.NewRGBA(image.Rect(0, 0, w*factor, h*factor))
	for y := range h {
		srcRow := y * rgba.Stride
		for x := range w {
			si := srcRow + x*4
			r, g, bl, a := rgba.Pix[si], rgba.Pix[si+1], rgba.Pix[si+2], rgba.Pix[si+3]
			for dy := range factor {
				dstRow := (y*factor + dy) * dst.Stride
				for dx := range factor {
					di := dstRow + (x*factor+dx)*4
					dst.Pix[di] = r
					dst.Pix[di+1] = g
					dst.Pix[di+2] = bl
					dst.Pix[di+3] = a
				}
			}
		}
	}
	return dst
}

func runOCR(img image.Image, scale int, psm, whitelist string) (ocrResult, error) {
	start := time.Now()
	if img == nil {
		return ocrResult{}, fmt.Errorf("nil image for OCR")
	}
	scaled := upscaleImage(img, scale)
	var buf bytes.Buffer
	if err := png.Encode(&buf, scaled); err != nil {
		return ocrResult{}, fmt.Errorf("encode OCR PNG: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	args := []string{"stdin", "stdout", "--psm", psm, "-l", "eng"}
	if whitelist != "" {
		args = append(args, "-c", "tessedit_char_whitelist="+whitelist)
	}
	args = append(args, "tsv")
	cmd := exec.CommandContext(ctx, "tesseract", args...)
	cmd.Stdin = &buf
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return ocrResult{}, fmt.Errorf("tesseract failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	var words []ocrWord
	var lines []string
	var curLineKey string
	var curLineWords []string
	flushLine := func() {
		if len(curLineWords) > 0 {
			lines = append(lines, strings.Join(curLineWords, " "))
			curLineWords = nil
		}
	}

	sc := bufio.NewScanner(&stdout)
	first := true
	for sc.Scan() {
		row := sc.Text()
		if first {
			first = false
			continue
		}
		cols := strings.Split(row, "\t")
		if len(cols) < 12 {
			continue
		}
		text := strings.TrimSpace(cols[11])
		if text == "" {
			continue
		}
		left, _ := strconv.Atoi(cols[6])
		top, _ := strconv.Atoi(cols[7])
		width, _ := strconv.Atoi(cols[8])
		height, _ := strconv.Atoi(cols[9])
		lineKey := cols[2] + ":" + cols[3] + ":" + cols[4]
		if lineKey != curLineKey {
			flushLine()
			curLineKey = lineKey
		}
		curLineWords = append(curLineWords, text)
		words = append(words, ocrWord{
			Text:    text,
			X:       left / scale,
			Y:       top / scale,
			W:       max(1, width/scale),
			H:       max(1, height/scale),
			LineKey: lineKey,
		})
	}
	flushLine()
	return ocrResult{
		Words:    words,
		Text:     strings.Join(lines, "\n"),
		Duration: time.Since(start),
	}, nil
}

func (r ocrResult) contains(substr string) bool {
	return strings.Contains(strings.ToLower(r.Text), strings.ToLower(substr))
}

func normalizeToken(s string) string {
	return strings.ToLower(strings.Trim(s, ".,:;!?()[]{}\"'`<>|"))
}

// findPhrase locates a multi-word phrase on a single OCR line and returns its
// bounding box in original image coordinates.
func (r ocrResult) findPhrase(phrase string) (x, y, w, h int, ok bool) {
	want := strings.Fields(strings.ToLower(phrase))
	if len(want) == 0 {
		return 0, 0, 0, 0, false
	}
	// First pass: exact normalized word sequence on the same line.
	for i := 0; i <= len(r.Words)-len(want); i++ {
		lineKey := r.Words[i].LineKey
		matched := true
		for j, wt := range want {
			wObj := r.Words[i+j]
			if wObj.LineKey != lineKey {
				matched = false
				break
			}
			got := normalizeToken(wObj.Text)
			if got != normalizeToken(wt) && !strings.Contains(got, normalizeToken(wt)) {
				matched = false
				break
			}
		}
		if matched {
			minX, minY := r.Words[i].X, r.Words[i].Y
			maxX, maxY := minX+r.Words[i].W, minY+r.Words[i].H
			for j := 1; j < len(want); j++ {
				wObj := r.Words[i+j]
				minX = min(minX, wObj.X)
				minY = min(minY, wObj.Y)
				maxX = max(maxX, wObj.X+wObj.W)
				maxY = max(maxY, wObj.Y+wObj.H)
			}
			return minX, minY, maxX - minX, maxY - minY, true
		}
	}
	return 0, 0, 0, 0, false
}

// parseCellSummary extracts the rating digit (0..5) and optional flag
// ("pick"/"reject") from the OCR output of a grid cell's summary strip.
func parseCellSummary(raw string) (rating int, flag string, ok bool) {
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "pick") {
		flag = "pick"
	} else if strings.Contains(lower, "reject") {
		flag = "reject"
	}
	for _, tok := range strings.Fields(lower) {
		for _, ch := range tok {
			if ch >= '0' && ch <= '5' {
				return int(ch - '0'), flag, true
			}
		}
	}
	return -1, flag, false
}

type uiClient interface {
	clientName() string
	capturePNG() (image.Image, error)
	clickAt(x, y int) error
	pressKey(key string) error
	typeText(text string) error
}

func ocrClientScreen(c uiClient) (ocrResult, error) {
	img, err := c.capturePNG()
	if err != nil {
		return ocrResult{}, fmt.Errorf("%s capturePNG: %w", c.clientName(), err)
	}
	return runOCR(img, 2, "11", "")
}

func ocrClientRect(c uiClient, rect image.Rectangle, psm, whitelist string) (ocrResult, error) {
	img, err := c.capturePNG()
	if err != nil {
		return ocrResult{}, fmt.Errorf("%s capturePNG: %w", c.clientName(), err)
	}
	return runOCR(cropImage(img, rect), 3, psm, whitelist)
}

func clickClientLabel(s *e2eStack, c uiClient, step, label string) {
	s.t.Helper()
	var cx, cy int
	var lastText string
	s.waitUntil(step+": locate "+label+" on "+c.clientName(), 15*time.Second, func() (bool, error) {
		res, err := ocrClientScreen(c)
		if err != nil {
			return false, err
		}
		lastText = res.Text
		x, y, w, h, ok := res.findPhrase(label)
		if !ok {
			return false, fmt.Errorf("label %q not found on %s (OCR=%q)", label, c.clientName(), compactText(lastText))
		}
		cx, cy = x+w/2, y+h/2
		return true, nil
	})
	if err := c.clickAt(cx, cy); err != nil {
		s.failStep(step, fmt.Sprintf("click %q at (%d,%d) on %s", label, cx, cy, c.clientName()), err.Error())
	}
}

func waitForClientText(s *e2eStack, c uiClient, step string, timeout time.Duration, substr string) ocrResult {
	s.t.Helper()
	var got ocrResult
	s.waitUntil(step+": "+c.clientName()+" shows "+substr, timeout, func() (bool, error) {
		res, err := ocrClientScreen(c)
		if err != nil {
			return false, err
		}
		got = res
		if res.contains(substr) {
			return true, nil
		}
		return false, fmt.Errorf("%s OCR did not contain %q (saw %q)", c.clientName(), substr, compactText(res.Text))
	})
	return got
}

type gridCellGeometry struct {
	ClickX      int
	ClickY      int
	SummaryRect image.Rectangle
}

// locateGridCell finds the grid toolbar via OCR ("Select all" and "Photos") and
// computes the exact click point and summary-strip crop rectangle for cell col (0..2).
func locateGridCell(s *e2eStack, c uiClient, step string, col int) gridCellGeometry {
	s.t.Helper()
	var geom gridCellGeometry
	s.waitUntil(step+": locate grid cell on "+c.clientName(), 15*time.Second, func() (bool, error) {
		res, err := ocrClientScreen(c)
		if err != nil {
			return false, err
		}
		sx, sy, _, _, ok := res.findPhrase("Select all")
		if !ok {
			return false, fmt.Errorf("grid toolbar 'Select all' not found on %s (OCR=%q)", c.clientName(), compactText(res.Text))
		}
		// Find "Photos" heading on the same toolbar band (left of "Select all").
		gridLeft := 197
		for _, w := range res.Words {
			if normalizeToken(w.Text) == "photos" && w.X < sx && w.X >= 150 && absInt(w.Y-sy) <= 20 {
				gridLeft = w.X
				break
			}
		}
		cellLeft := gridLeft + 4 + col*(214+8)
		cellTop := sy + 26
		geom = gridCellGeometry{
			ClickX: cellLeft + 107,
			ClickY: cellTop + 72,
			// Generous cell-footer strip containing "<n> ★ [· <flag>]"; read with
			// sparse-text PSM 11 so minor font/platform baseline shifts are tolerated.
			SummaryRect: image.Rect(cellLeft+4, sy+184, cellLeft+210, sy+210),
		}
		return true, nil
	})
	return geom
}

func readGridCell(c uiClient, geom gridCellGeometry) (rating int, flag string, raw string, ocrDur time.Duration, err error) {
	res, err := ocrClientRect(c, geom.SummaryRect, "11", "012345abcdefghijklmnopqrstuvwxyz* ")
	if err != nil {
		return -1, "", "", 0, err
	}
	rating, flag, ok := parseCellSummary(res.Text)
	if !ok {
		return -1, "", res.Text, res.Duration, fmt.Errorf("could not parse rating from %s cell OCR %q", c.clientName(), strings.TrimSpace(res.Text))
	}
	return rating, flag, strings.TrimSpace(res.Text), res.Duration, nil
}

func waitForCell(s *e2eStack, c uiClient, step string, geom gridCellGeometry, timeout time.Duration, wantRating int, wantFlag string) (raw string, ocrDur time.Duration) {
	s.t.Helper()
	s.waitUntil(step, timeout, func() (bool, error) {
		r, f, text, dur, err := readGridCell(c, geom)
		if err != nil {
			return false, err
		}
		raw, ocrDur = text, dur
		if r != wantRating {
			return false, fmt.Errorf("%s cell rating=%d (raw=%q), want %d", c.clientName(), r, text, wantRating)
		}
		if wantFlag != "" && f != wantFlag {
			return false, fmt.Errorf("%s cell flag=%q (raw=%q), want %q", c.clientName(), f, text, wantFlag)
		}
		return true, nil
	})
	return raw, ocrDur
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func compactText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 220 {
		return s[:220] + "..."
	}
	return s
}

func maxSlice(vals []int64) int64 {
	var m int64
	for _, v := range vals {
		if v > m {
			m = v
		}
	}
	return m
}
