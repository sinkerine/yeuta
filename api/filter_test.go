package api

import (
	"encoding/json"
	"testing"
)

func TestFilterUnmarshalJSON(t *testing.T) {
	var filter Filter
	if err := json.Unmarshal([]byte(`{"version":1,"source":{"folder":{"root":"photos","path":"","recursive":true}},"text":{"query":"harbor","in":["file_name"]},"rating":{"op":"gte","value":3},"edited":false,"aperture":{"max":4},"location":{"on":["server"]}}`), &filter); err != nil {
		t.Fatal(err)
	}
	if filter.Source == nil || filter.Source.Folder == nil || !filter.Source.Folder.Recursive || filter.Edited == nil || *filter.Edited || filter.Aperture == nil || filter.Aperture.Min != nil || filter.Aperture.Max == nil || *filter.Aperture.Max != 4 {
		t.Fatalf("optional filter values not preserved: %+v", filter)
	}
	for _, payload := range []string{
		`null`, `{}`, `{"version":2}`, `{"version":1,"stacked":true}`, `{"version":1,"description":"harbor"}`,
		`{"version":1,"Flag":["pick"]}`, `{"version":1,"source":{"folder":{"Root":"photos","path":""}}}`,
		`{"version":1,"source":{"folder":{"root":"photos","recusive":true}}}`,
		`{"version":1,"source":{"folder":{},"collection_id":2}}`,
		`{"version":1,"source":{"bogus":1}}`, `{"version":1,"text":{"bogus":1}}`,
		`{"version":1,"rating":{"bogus":1}}`, `{"version":1,"captured":{"bogus":1}}`,
		`{"version":1,"iso":{"bogus":1}}`, `{"version":1,"location":{"bogus":1}}`,
	} {
		if err := json.Unmarshal([]byte(payload), &filter); err == nil {
			t.Errorf("accepted %s", payload)
		}
	}
}

func TestTargetFilterRejectsSource(t *testing.T) {
	var target Target
	if err := json.Unmarshal([]byte(`{"folder":{"root":"photos","path":""},"filter":{"version":1,"flag":["pick"]}}`), &target); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"folder":{"root":"photos","path":""},"filter":{"version":1,"source":{"collection_id":1}}}`), &target); err == nil {
		t.Fatal("folder target accepted a filter with a source")
	}
}

func TestErrorCodes(t *testing.T) {
	got := []ErrorCode{InvalidArgument, ForbiddenOrigin, NotFound, Conflict, Unavailable, TooMany, StorageFull}
	want := []string{"invalid_argument", "forbidden_origin", "not_found", "conflict", "unavailable", "too_many", "storage_full"}
	for i, code := range got {
		if string(code) != want[i] {
			t.Errorf("error code = %q, want %q", code, want[i])
		}
	}
	body, err := json.Marshal(ErrorResponse{Error: Error{Code: Conflict, Message: "changed", Details: map[string]int{"current": 2}}})
	if err != nil || string(body) != `{"error":{"code":"conflict","message":"changed","details":{"current":2}}}` {
		t.Fatalf("error envelope = %s, %v", body, err)
	}
}

func TestFilterDefaultsPreserveEncoding(t *testing.T) {
	// Saved smart filters also participate in change_id request identity. Making
	// the MCP arguments optional must not rewrite the API's canonical encoding.
	filter := Filter{Version: FilterVersion, Text: &TextFilter{Query: "harbor"}}
	encoded, err := json.Marshal(filter)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(encoded); got != `{"version":1,"text":{"query":"harbor","in":null}}` {
		t.Fatal(got)
	}
	sort, err := json.Marshal(DefaultSort())
	if err != nil {
		t.Fatal(err)
	}
	if got := string(sort); got != `{"by":"captured","desc":false}` {
		t.Fatal(got)
	}
}
