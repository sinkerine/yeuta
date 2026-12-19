package httpapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
)

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (d *deadlineRecorder) SetReadDeadline(t time.Time) error {
	d.deadlines = append(d.deadlines, t)
	return nil
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestReadJSONBodyClearsReadDeadlineAfterRead(t *testing.T) {
	t.Run("clears_on_complete_read", func(t *testing.T) {
		rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/echo", strings.NewReader(`{"value":1}`))
		if _, err := ReadJSONBody(rec, req); err != nil {
			t.Fatal(err)
		}
		if len(rec.deadlines) != 2 || rec.deadlines[0].IsZero() || !rec.deadlines[1].IsZero() {
			t.Fatalf("read deadlines = %v, want [non-zero, zero]", rec.deadlines)
		}
	})
	t.Run("preserves_expired_deadline_on_read_failure", func(t *testing.T) {
		rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/echo", errReader{err: io.ErrUnexpectedEOF})
		if _, err := ReadJSONBody(rec, req); err == nil {
			t.Fatal("expected error from failing body reader")
		}
		if len(rec.deadlines) != 1 || rec.deadlines[0].IsZero() {
			t.Fatalf("read deadlines = %v, want single non-zero deadline", rec.deadlines)
		}
	})
}

func TestJSONBodyLimitAndDeadlineRawTCP(t *testing.T) {
	prevTimeout := JSONBodyReadTimeout
	JSONBodyReadTimeout = 250 * time.Millisecond
	t.Cleanup(func() { JSONBodyReadTimeout = prevTimeout })

	var putReceived int64
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := ln.Addr().String()
	srv := NewServer(host, []string{host}, nil, func(mux *http.ServeMux) {
		mux.HandleFunc("POST /api/v1/echo", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Value int `json:"value"`
			}
			if err := decodeJSON(w, r, &req); err != nil {
				writeLibraryError(w, r, err)
				return
			}
			writeJSON(w, req)
		})
		mux.HandleFunc("POST /api/v1/slow", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Value int `json:"value"`
			}
			if err := decodeJSON(w, r, &req); err != nil {
				writeLibraryError(w, r, err)
				return
			}
			// Wait longer than JSONBodyReadTimeout while observing r.Context() to prove
			// the read deadline was cleared after reading the body.
			select {
			case <-time.After(450 * time.Millisecond):
			case <-r.Context().Done():
				writeLibraryError(w, r, r.Context().Err())
				return
			}
			writeJSON(w, req)
		})
		mux.HandleFunc("PUT /api/v1/uploads/{token}", func(w http.ResponseWriter, r *http.Request) {
			n, err := io.Copy(io.Discard, r.Body)
			if err != nil {
				writeUploadError(w, err)
				return
			}
			putReceived = n
			writeJSON(w, map[string]int64{"bytes": n})
		})
		mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			controller := http.NewResponseController(w)
			_, _ = io.WriteString(w, ": connected\n\n")
			_ = controller.Flush()
			time.Sleep(400 * time.Millisecond)
			_, _ = io.WriteString(w, "event: change\ndata: {\"kind\":\"folder\",\"ids\":[1]}\n\n")
			_ = controller.Flush()
		})
	})
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})

	dial := func(t *testing.T) net.Conn {
		t.Helper()
		conn, err := net.DialTimeout("tcp4", host, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		return conn
	}

	t.Run("stalled_body_times_out_and_closes_connection", func(t *testing.T) {
		prefix := `{"val`
		for _, framing := range []string{"content_length", "chunked"} {
			for _, missing := range []int{100, 200 << 10, 900 << 10} {
				name := fmt.Sprintf("%s_%d_missing", framing, missing)
				t.Run(name, func(t *testing.T) {
					conn := dial(t)
					_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
					start := time.Now()
					total := len(prefix) + missing
					var err error
					if framing == "content_length" {
						_, err = fmt.Fprintf(conn, "POST /api/v1/echo HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s", host, total, prefix)
					} else {
						_, err = fmt.Fprintf(conn, "POST /api/v1/echo HTTP/1.1\r\nHost: %s\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s", host, total, prefix)
					}
					if err != nil {
						t.Fatal(err)
					}
					reader := bufio.NewReader(conn)
					resp, err := http.ReadResponse(reader, nil)
					if err != nil {
						t.Fatalf("expected timeout response, got read err after %v: %v", time.Since(start), err)
					}
					var body api.ErrorResponse
					if decErr := json.NewDecoder(resp.Body).Decode(&body); decErr != nil {
						t.Fatalf("decode error response: %v", decErr)
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					elapsed := time.Since(start)
					if resp.StatusCode != http.StatusBadRequest || body.Error.Code != api.InvalidArgument || elapsed > 2*time.Second {
						t.Fatalf("stalled body (%s): status=%d code=%s elapsed=%v", name, resp.StatusCode, body.Error.Code, elapsed)
					}
					if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
						t.Fatalf("stalled body (%s): expected server to close connection (EOF), got %v after %v", name, err, time.Since(start))
					}
				})
			}
		}
	})

	t.Run("trickled_body_times_out", func(t *testing.T) {
		conn := dial(t)
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		payload := `{"value":42}`
		_, err := fmt.Fprintf(conn, "POST /api/v1/echo HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n", host, len(payload))
		if err != nil {
			t.Fatal(err)
		}
		type readResult struct {
			resp   *http.Response
			reader *bufio.Reader
			err    error
		}
		done := make(chan readResult, 1)
		go func() {
			reader := bufio.NewReader(conn)
			resp, err := http.ReadResponse(reader, nil)
			done <- readResult{resp: resp, reader: reader, err: err}
		}()
		for i := 0; i < len(payload); i++ {
			if _, err := conn.Write([]byte{payload[i]}); err != nil {
				break
			}
			time.Sleep(60 * time.Millisecond)
		}
		res := <-done
		if res.err != nil {
			t.Fatalf("trickled body: expected 400 response, got read err: %v", res.err)
		}
		defer func() { _ = res.resp.Body.Close() }()
		var body api.ErrorResponse
		if err := json.NewDecoder(res.resp.Body).Decode(&body); err != nil {
			t.Fatalf("trickled body: decode error response: %v", err)
		}
		_, _ = io.Copy(io.Discard, res.resp.Body)
		if res.resp.StatusCode != http.StatusBadRequest || body.Error.Code != api.InvalidArgument {
			t.Fatalf("trickled body: status=%d code=%s", res.resp.StatusCode, body.Error.Code)
		}
		if _, err := res.reader.ReadByte(); !errors.Is(err, io.EOF) {
			t.Fatalf("trickled body: expected server to close connection (EOF), got %v", err)
		}
	})

	t.Run("exact_limit_succeeds", func(t *testing.T) {
		conn := dial(t)
		base := `{"value":7}`
		body := base + strings.Repeat(" ", MaxJSONBodyBytes-len(base))
		if len(body) != MaxJSONBodyBytes {
			t.Fatalf("body length = %d, want %d", len(body), MaxJSONBodyBytes)
		}
		_, err := fmt.Fprintf(conn, "POST /api/v1/echo HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s", host, len(body), body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var got struct {
			Value int `json:"value"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusOK || got.Value != 7 {
			t.Fatalf("exact limit: status=%d got=%+v err=%v", resp.StatusCode, got, err)
		}
	})

	t.Run("one_byte_over_limit_returns_413_too_many", func(t *testing.T) {
		conn := dial(t)
		base := `{"value":7}`
		body := base + strings.Repeat(" ", MaxJSONBodyBytes-len(base)+1)
		if len(body) != MaxJSONBodyBytes+1 {
			t.Fatalf("body length = %d, want %d", len(body), MaxJSONBodyBytes+1)
		}
		_, err := fmt.Fprintf(conn, "POST /api/v1/echo HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s", host, len(body), body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var got api.ErrorResponse
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusRequestEntityTooLarge || got.Error.Code != api.TooMany {
			t.Fatalf("over limit: status=%d got=%+v err=%v", resp.StatusCode, got, err)
		}
	})

	t.Run("chunked_over_limit_without_content_length_returns_413_too_many", func(t *testing.T) {
		conn := dial(t)
		base := `{"value":7}`
		body := base + strings.Repeat(" ", MaxJSONBodyBytes-len(base)+1)
		_, err := fmt.Fprintf(conn, "POST /api/v1/echo HTTP/1.1\r\nHost: %s\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n0\r\n\r\n", host, len(body), body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var got api.ErrorResponse
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusRequestEntityTooLarge || got.Error.Code != api.TooMany {
			t.Fatalf("chunked over limit: status=%d got=%+v err=%v", resp.StatusCode, got, err)
		}
	})

	t.Run("second_request_on_same_connection_after_slow_handler", func(t *testing.T) {
		conn := dial(t)
		reader := bufio.NewReader(conn)
		req1 := `{"value":11}`
		_, err := fmt.Fprintf(conn, "POST /api/v1/slow HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s", host, len(req1), req1)
		if err != nil {
			t.Fatal(err)
		}
		resp1, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatalf("slow handler response: %v", err)
		}
		var got1 struct {
			Value int `json:"value"`
		}
		if err := json.NewDecoder(resp1.Body).Decode(&got1); err != nil || resp1.StatusCode != http.StatusOK || got1.Value != 11 {
			t.Fatalf("first slow request: status=%d got=%+v err=%v", resp1.StatusCode, got1, err)
		}
		_ = resp1.Body.Close()

		req2 := `{"value":22}`
		_, err = fmt.Fprintf(conn, "POST /api/v1/echo HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s", host, len(req2), req2)
		if err != nil {
			t.Fatalf("second request write on kept-alive conn: %v", err)
		}
		resp2, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatalf("second request read on kept-alive conn: %v", err)
		}
		defer func() { _ = resp2.Body.Close() }()
		var got2 struct {
			Value int `json:"value"`
		}
		if err := json.NewDecoder(resp2.Body).Decode(&got2); err != nil || resp2.StatusCode != http.StatusOK || got2.Value != 22 {
			t.Fatalf("second request: status=%d got=%+v err=%v", resp2.StatusCode, got2, err)
		}
	})

	t.Run("put_upload_not_limited_or_timed_out", func(t *testing.T) {
		conn := dial(t)
		total := MaxJSONBodyBytes + 4096
		_, err := fmt.Fprintf(conn, "PUT /api/v1/uploads/tok HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n", host, total)
		if err != nil {
			t.Fatal(err)
		}
		chunk := bytes.Repeat([]byte("a"), total/4)
		for i := range 4 {
			if i > 0 {
				time.Sleep(110 * time.Millisecond) // total > 330ms > 250ms JSONBodyReadTimeout
			}
			if _, err := conn.Write(chunk); err != nil {
				t.Fatalf("PUT chunk %d: %v", i, err)
			}
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK || putReceived != int64(total) {
			t.Fatalf("PUT upload: status=%d received=%d want=%d", resp.StatusCode, putReceived, total)
		}
	})

	t.Run("sse_not_cut_by_json_read_deadline", func(t *testing.T) {
		conn := dial(t)
		_, err := fmt.Fprintf(conn, "GET /api/v1/events HTTP/1.1\r\nHost: %s\r\n\r\n", host)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"kind":"folder"`) {
			t.Fatalf("SSE: status=%d body=%q err=%v", resp.StatusCode, body, err)
		}
	})
}

func TestLargestLegitimateJSONRequestsFit(t *testing.T) {
	t.Run("explicit_target_1000_large_ids", func(t *testing.T) {
		ids := make([]int64, api.MaxExplicitTargetPhotos)
		for i := range ids {
			ids[i] = math.MaxInt64 - int64(i)
		}
		rating := 5
		req := api.UpdatePhotosRequest{
			TargetWriteRequest: api.TargetWriteRequest{
				WriteRequest: api.WriteRequest{ClientName: "Desktop client", ClientID: strings.Repeat("c", api.MaxClientIDBytes), ChangeID: "11111111-1111-4111-8111-111111111111"},
				Target:       api.Target{PhotoIDs: ids},
			},
			Rating: &rating,
		}
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) >= MaxJSONBodyBytes {
			t.Fatalf("1000-ID target size %d >= %d", len(raw), MaxJSONBodyBytes)
		}
		var decoded api.UpdatePhotosRequest
		if err := decodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)), &decoded); err != nil {
			t.Fatalf("decode 1000-ID target: %v", err)
		}
		if len(decoded.Target.PhotoIDs) != api.MaxExplicitTargetPhotos || decoded.Target.PhotoIDs[0] != math.MaxInt64 {
			t.Fatalf("decoded target mismatch: len=%d first=%d", len(decoded.Target.PhotoIDs), decoded.Target.PhotoIDs[0])
		}
	})

	t.Run("full_filter", func(t *testing.T) {
		edited := true
		isoMin, isoMax := 100, 12800
		apMin, apMax := 1.4, 16.0
		shMin, shMax := 0.00025, 30.0
		flMin, flMax := 14.0, 600.0
		limit := api.MaxSearchPageSize
		req := api.SearchPhotosRequest{
			Filter: api.Filter{
				Version:        api.FilterVersion,
				Source:         &api.FilterSource{Folder: &api.FolderRef{Root: "photos", Path: "2026/12/trip", Recursive: true}},
				Text:           &api.TextFilter{Query: "sunset over harbor", In: []api.TextField{api.TextFileName, api.TextFolder, api.TextTag, api.TextCamera, api.TextLens}},
				Rating:         &api.RatingFilter{Op: api.RatingGTE, Value: 3},
				Flag:           []api.Flag{api.FlagPick, api.FlagNone},
				ColorLabel:     []api.ColorLabel{api.ColorRed, api.ColorYellow, api.ColorGreen, api.ColorBlue, api.ColorPurple},
				Edited:         &edited,
				Captured:       &api.CaptureDateRange{From: "2026-01-01", To: "2026-12-31"},
				Camera:         []string{"SONY ILCE-7CM2", "SONY ILCE-7RM5"},
				Lens:           []string{"FE 35mm F1.4 GM", "FE 70-200mm F2.8 GM OSS II"},
				ISO:            &api.NumberRange[int]{Min: &isoMin, Max: &isoMax},
				Aperture:       &api.NumberRange[float64]{Min: &apMin, Max: &apMax},
				ShutterSeconds: &api.NumberRange[float64]{Min: &shMin, Max: &shMax},
				FocalMM:        &api.NumberRange[float64]{Min: &flMin, Max: &flMax},
				Orientation:    []string{"landscape", "portrait", "square"},
				Tag:            []string{"travel", "landscape", "golden-hour", "harbor"},
				Location:       &api.LocationFilter{On: []string{"server"}, NotOn: []string{"laptop"}},
			},
			Sort:   &api.Sort{By: api.SortCaptured, Desc: true},
			Offset: 500,
			Limit:  &limit,
		}
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) >= MaxJSONBodyBytes {
			t.Fatalf("full filter size %d >= %d", len(raw), MaxJSONBodyBytes)
		}
		var decoded api.SearchPhotosRequest
		if err := decodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)), &decoded); err != nil {
			t.Fatalf("decode full filter: %v", err)
		}
		if decoded.Filter.Version != api.FilterVersion || decoded.Filter.Text == nil || decoded.Filter.Text.Query != "sunset over harbor" {
			t.Fatalf("decoded filter mismatch: %+v", decoded.Filter)
		}
	})

	t.Run("page_of_summaries", func(t *testing.T) {
		ids := make([]int64, api.MaxPhotoSummaries)
		for i := range ids {
			ids[i] = math.MaxInt64 - int64(i)
		}
		raw, err := json.Marshal(api.GetPhotoSummariesRequest{PhotoIDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) >= MaxJSONBodyBytes {
			t.Fatalf("summaries page size %d >= %d", len(raw), MaxJSONBodyBytes)
		}
		var decoded api.GetPhotoSummariesRequest
		if err := decodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)), &decoded); err != nil {
			t.Fatalf("decode summaries page: %v", err)
		}
		if len(decoded.PhotoIDs) != api.MaxPhotoSummaries || decoded.PhotoIDs[0] != math.MaxInt64 {
			t.Fatalf("decoded summaries mismatch: len=%d first=%d", len(decoded.PhotoIDs), decoded.PhotoIDs[0])
		}
	})

	t.Run("oversized_returns_too_many_api_error", func(t *testing.T) {
		var target struct{}
		oversized := strings.Repeat(" ", MaxJSONBodyBytes+1)
		err := decodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(oversized)), &target)
		var apiErr api.Error
		if !errors.As(err, &apiErr) || apiErr.Code != api.TooMany {
			t.Fatalf("err = %v, want api.Error{Code: too_many}", err)
		}
	})
}
