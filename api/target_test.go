package api_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sinkerine/yeuta/api"
)

func TestTargetRejectsUnknownFields(t *testing.T) {
	for _, input := range []string{
		`{"target":{"folder":{"root":"photos","path":""},"max_photo":1}}`,
		`{"target":{"folder":{"root":"photos","path":""},"MAX_PHOTOS":1}}`,
		`{"target":{"folder":{"root":"photos","path":"","recurse":true}}}`,
		`{"target":{"folder":{"root":"photos","PATH":"trip"}}}`,
	} {
		t.Run(input, func(t *testing.T) {
			var request api.TargetWriteRequest
			decoder := json.NewDecoder(strings.NewReader(input))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&request); err == nil {
				t.Fatal("decoded target with unknown field")
			}
		})
	}
}

func TestFolderRefRejectsUnknownFields(t *testing.T) {
	for _, input := range []string{
		`{"root":"photos","path":"trip","recurse":true}`,
		`{"root":"photos","path":"trip","RECURSIVE":true}`,
	} {
		var folder api.FolderRef
		if err := json.Unmarshal([]byte(input), &folder); err == nil {
			t.Errorf("decoded folder with unknown field: %s", input)
		}
	}
}

func TestTargetDecodesExactFields(t *testing.T) {
	var target api.Target
	if err := json.Unmarshal([]byte(`{"folder":{"root":"photos","path":"trip","recursive":true},"filter":{"version":1},"max_photos":5}`), &target); err != nil {
		t.Fatal(err)
	}
	if target.Folder == nil || *target.Folder != (api.FolderRef{Root: "photos", Path: "trip", Recursive: true}) || target.Filter == nil || target.Filter.Version != 1 || target.MaxPhotos == nil || *target.MaxPhotos != 5 {
		t.Fatalf("decoded target: %+v", target)
	}
}
