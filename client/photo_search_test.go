package client

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
)

func TestReadPhotoSearchTruncationAndFraming(t *testing.T) {
	for _, tc := range []struct {
		body      string
		want      error
		callbacks int
	}{
		{`{"offset":0,"total":0,"photo_ids":[]}`, nil, 1},
		{`{"offset":0,"total":1,"photo_ids":[1]}`, nil, 1},
		{``, io.ErrUnexpectedEOF, 0},
		{`{"offset":1,"total":1,"photo_ids":[1]}`, errors.New("invalid"), 0},
		{`{"total":0,"photo_ids":[]}`, errors.New("missing offset"), 0},
		{`{"offset":0,"photo_ids":[]}`, errors.New("missing total"), 0},
		{`{"offset":0,"total":0,"photo_ids":[]} {"offset":0,"total":0,"photo_ids":[]}`, errors.New("trailing"), 1},
	} {
		called := 0
		err := ReadPhotoSearch(strings.NewReader(tc.body), func(api.PhotoSearchPart) error { called++; return nil })
		if (err == nil) != (tc.want == nil) || tc.want == io.ErrUnexpectedEOF && !errors.Is(err, tc.want) || called != tc.callbacks {
			t.Fatalf("%s: error=%v callbacks=%d", tc.body, err, called)
		}
	}
}

func TestReadPhotoSearchDeliversFirstPartBeforeEOF(t *testing.T) {
	r, w := io.Pipe()
	defer func() { _ = r.Close(); _ = w.Close() }()
	parts := make(chan api.PhotoSearchPart, 2)
	done := make(chan error, 1)
	go func() { done <- ReadPhotoSearch(r, func(p api.PhotoSearchPart) error { parts <- p; return nil }) }()
	first := api.PhotoSearchPart{Total: 501, PhotoIDs: make([]int64, 500)}
	for i := range first.PhotoIDs {
		first.PhotoIDs[i] = int64(i + 1)
	}
	if err := json.NewEncoder(w).Encode(first); err != nil {
		t.Fatal(err)
	}
	select {
	case part := <-parts:
		if part.Total != 501 || part.Offset != 0 || len(part.PhotoIDs) != 500 || part.PhotoIDs[499] != 500 {
			t.Fatal(part)
		}
	case <-time.After(time.Second):
		t.Fatal("first part was not delivered while the stream was open")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated stream: %v", err)
	}
}
