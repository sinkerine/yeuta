//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"strings"
	"sync"
	"time"
)

type uiClient interface {
	clientName() string
	capturePNG() (image.Image, error)
	clickAt(x, y int) error
	pressKey(key string) error
	typeText(text string) error
}

func ocrClientRect(c uiClient, rect image.Rectangle, psm, whitelist string) (ocrResult, error) {
	img, err := c.capturePNG()
	if err != nil {
		return ocrResult{}, fmt.Errorf("%s capturePNG: %w", c.clientName(), err)
	}
	return runOCR(cropImage(img, rect), 3, psm, whitelist)
}

// clickClientLabel locates label as an exact phrase inside the specified
// bounded UI region, confirms the label is visible before clicking, and clicks
// its center in full-window coordinates.
func clickClientLabel(s *e2eStack, c uiClient, region uiRegion, step, label string) {
	s.t.Helper()
	var cx, cy int
	var lastText string
	s.waitUntil(step+": locate "+label+" on "+c.clientName(), 15*time.Second, func() (bool, error) {
		img, err := c.capturePNG()
		if err != nil {
			return false, fmt.Errorf("%s capturePNG: %w", c.clientName(), err)
		}
		x, y, w, h, res, ok, err := locatePhraseInRegion(img, region, label)
		if err != nil {
			return false, err
		}
		lastText = res.Text
		if !ok {
			return false, fmt.Errorf("label %q not found in %s on %s (OCR=%q)", label, region, c.clientName(), compactText(lastText))
		}
		cx, cy = x+w/2, y+h/2
		return true, nil
	})
	if err := c.clickAt(cx, cy); err != nil {
		s.failStep(step, fmt.Sprintf("click %q at (%d,%d) on %s", label, cx, cy, c.clientName()), err.Error())
	}
}

// waitForClientText waits until phrase appears as an exact token sequence
// inside the specified bounded UI region.
func waitForClientText(s *e2eStack, c uiClient, region uiRegion, step string, timeout time.Duration, phrase string) ocrResult {
	s.t.Helper()
	var got ocrResult
	s.waitUntil(step+": "+c.clientName()+" shows "+phrase, timeout, func() (bool, error) {
		img, err := c.capturePNG()
		if err != nil {
			return false, fmt.Errorf("%s capturePNG: %w", c.clientName(), err)
		}
		res, ok, err := matchTextInRegion(img, region, phrase)
		if err != nil {
			return false, err
		}
		got = res
		if ok {
			return true, nil
		}
		return false, fmt.Errorf("%s %s OCR did not contain exact phrase %q (saw %q)", c.clientName(), region, phrase, compactText(res.Text))
	})
	return got
}

type gridCellGeometry struct {
	ClickX      int
	ClickY      int
	SummaryRect image.Rectangle
}

// locateGridCell finds the grid toolbar via bounded OCR ("Select all" and
// "Photos") and computes the exact click point and summary-strip crop
// rectangle for cell col (0..2).
func locateGridCell(s *e2eStack, c uiClient, step string, col int) gridCellGeometry {
	s.t.Helper()
	var geom gridCellGeometry
	s.waitUntil(step+": locate grid cell on "+c.clientName(), 15*time.Second, func() (bool, error) {
		img, err := c.capturePNG()
		if err != nil {
			return false, fmt.Errorf("%s capturePNG: %w", c.clientName(), err)
		}
		sx, sy, _, _, res, ok, err := locatePhraseInRegion(img, regionGridToolbar, "Select all")
		if err != nil {
			return false, err
		}
		if !ok {
			return false, fmt.Errorf("grid toolbar 'Select all' not found in %s on %s (OCR=%q)", regionGridToolbar, c.clientName(), compactText(res.Text))
		}
		// Find "Photos" heading on the same toolbar band (left of "Select all").
		gridLeft := 197
		for _, w := range res.Words {
			if normalizeToken(w.Text) == "photos" && w.X < sx && w.X >= 150 && absInt(w.Y-sy) <= 24 {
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

type captureAttempt struct {
	CaptureStart time.Time
	CaptureEnd   time.Time
	OCRDur       time.Duration
	Rating       int
	Flag         string
	Raw          string
	Matched      bool
	Err          error
}

const syncCaptureInterval = 30 * time.Millisecond

type syncPollResult struct {
	Client                 string
	CaptureInterval        time.Duration
	InputSent              time.Time
	InputAck               time.Time
	FirstMatchCaptureStart time.Time
	FirstMatchCaptureEnd   time.Time
	FirstMatchOCRDur       time.Duration
	Attempts               []captureAttempt
	Matched                bool
	LastErr                error
}

func (r syncPollResult) deliveryToCaptureStart() time.Duration {
	if !r.Matched {
		return 0
	}
	return r.FirstMatchCaptureStart.Sub(r.InputSent)
}

func (r syncPollResult) driverDuration() time.Duration {
	return r.InputAck.Sub(r.InputSent)
}

func (r syncPollResult) summary() string {
	var totalCap, totalOCR time.Duration
	for _, a := range r.Attempts {
		totalCap += a.CaptureEnd.Sub(a.CaptureStart)
		totalOCR += a.OCRDur
	}
	matchCap := r.FirstMatchCaptureEnd.Sub(r.FirstMatchCaptureStart)
	return fmt.Sprintf("capture_interval=%s driver=%s delivery_to_capture=%s match_capture=%s match_ocr=%s total_capture=%s total_ocr=%s attempts=%d",
		r.CaptureInterval.Round(time.Millisecond),
		r.driverDuration().Round(time.Millisecond),
		r.deliveryToCaptureStart().Round(time.Millisecond),
		matchCap.Round(time.Millisecond),
		r.FirstMatchOCRDur.Round(time.Millisecond),
		totalCap.Round(time.Millisecond),
		totalOCR.Round(time.Millisecond),
		len(r.Attempts),
	)
}

// pollCellForSync polls a receiving client independently on a single monotonic
// timeline from inputSent, recording every screen capture start/end and every
// OCR duration separately. Captures run at a fixed short interval without
// blocking on prior OCR calls so host OCR latency never inflates the
// delivery-to-capture measurement.
func pollCellForSync(ctx context.Context, c uiClient, geom gridCellGeometry, timeout time.Duration, wantRating int, wantFlag string, inputSent time.Time) syncPollResult {
	out := syncPollResult{
		Client:          c.clientName(),
		CaptureInterval: syncCaptureInterval,
		InputSent:       inputSent,
	}
	pollCtx, pollCancel := context.WithTimeout(ctx, timeout)
	defer pollCancel()

	type capturedFrame struct {
		capStart time.Time
		capEnd   time.Time
		crop     *image.RGBA
	}
	frames := make(chan capturedFrame, 32)
	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for fr := range frames {
			res, ocrErr := runOCR(fr.crop, 3, "11", "012345abcdefghijklmnopqrstuvwxyz* ")
			attempt := captureAttempt{
				CaptureStart: fr.capStart,
				CaptureEnd:   fr.capEnd,
				OCRDur:       res.Duration,
				Raw:          strings.TrimSpace(res.Text),
				Err:          ocrErr,
			}
			if ocrErr == nil {
				r, f, ok := parseCellSummary(res.Text)
				attempt.Rating = r
				attempt.Flag = f
				if !ok {
					attempt.Err = fmt.Errorf("could not parse rating from %s cell OCR %q", c.clientName(), attempt.Raw)
				} else if r == wantRating && (wantFlag == "" || f == wantFlag) {
					attempt.Matched = true
				} else {
					attempt.Err = fmt.Errorf("%s cell rating=%d flag=%q (raw=%q), want %d/%q", c.clientName(), r, f, attempt.Raw, wantRating, wantFlag)
				}
			}
			mu.Lock()
			out.Attempts = append(out.Attempts, attempt)
			if attempt.Matched && !out.Matched {
				out.FirstMatchCaptureStart = fr.capStart
				out.FirstMatchCaptureEnd = fr.capEnd
				out.FirstMatchOCRDur = res.Duration
				out.Matched = true
				mu.Unlock()
				pollCancel()
				return
			}
			out.LastErr = attempt.Err
			mu.Unlock()
		}
	}()

	var lastPix []byte
	ticker := time.NewTicker(syncCaptureInterval)
	defer ticker.Stop()
captureLoop:
	for pollCtx.Err() == nil {
		capStart := time.Now()
		img, err := c.capturePNG()
		capEnd := time.Now()
		if err != nil {
			mu.Lock()
			out.Attempts = append(out.Attempts, captureAttempt{
				CaptureStart: capStart,
				CaptureEnd:   capEnd,
				Err:          err,
			})
			out.LastErr = err
			mu.Unlock()
		} else {
			cropped := cropImage(img, geom.SummaryRect)
			b := cropped.Bounds()
			rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
			draw.Draw(rgba, rgba.Bounds(), cropped, b.Min, draw.Src)
			if lastPix == nil || !bytes.Equal(rgba.Pix, lastPix) {
				lastPix = append(lastPix[:0], rgba.Pix...)
				select {
				case frames <- capturedFrame{capStart: capStart, capEnd: capEnd, crop: rgba}:
				case <-pollCtx.Done():
					break captureLoop
				}
			}
		}
		select {
		case <-pollCtx.Done():
			break captureLoop
		case <-ticker.C:
		}
	}
	close(frames)
	wg.Wait()
	return out
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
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
