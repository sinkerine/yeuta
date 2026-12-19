package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/sinkerine/yeuta/api"
)

// legacyDecodeJSON preserves the pre-Item-16 v1 decoder so the comparison table
// verifies that only duplicate-key acceptance changed.
func legacyDecodeJSON(body string, target any) error {
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return api.Error{Code: api.InvalidArgument, Message: "invalid JSON: " + err.Error()}
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return api.Error{Code: api.InvalidArgument, Message: "expected a single JSON value"}
	}
	return nil
}

func TestDecodeJSONDuplicateKeysAndParityWithLegacy(t *testing.T) {
	t.Run("duplicate_keys_rejected_at_every_depth", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
			newT func() any
		}{
			{
				name: "top_level",
				body: `{"client_name":"first","client_name":"second","file_name":"a.arw"}`,
				newT: func() any { return new(api.CreateUploadRequest) },
			},
			{
				name: "nested_object",
				body: `{"client_name":"ui","target":{"folder":{"root":"photos","path":"a","path":"b"}}}`,
				newT: func() any { return new(api.UpdatePhotosRequest) },
			},
			{
				name: "deeply_nested_filter",
				body: `{"filter":{"version":1,"rating":{"op":"gte","value":1,"value":5}}}`,
				newT: func() any { return new(api.SearchPhotosRequest) },
			},
			{
				name: "array_element_object",
				body: `{"items":[{"id":1,"id":2}]}`,
				newT: func() any {
					return new(struct {
						Items []struct {
							ID int `json:"id"`
						} `json:"items"`
					})
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				err := decodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body)), tc.newT())
				var apiErr api.Error
				if !errors.As(err, &apiErr) || apiErr.Code != api.InvalidArgument {
					t.Fatalf("duplicate key %s: err = %v, want invalid_argument", tc.name, err)
				}
			})
		}
	})

	t.Run("non_duplicate_behavior_matches_legacy", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
			newT func() any
		}{
			{
				name: "field_name_case_insensitive",
				body: `{"Client_Name":"ui","FILE_NAME":"a.arw"}`,
				newT: func() any { return new(api.CreateUploadRequest) },
			},
			{
				name: "unknown_field_error_names_field",
				body: `{"client_name":"ui","file_name":"a.arw","typo_field":1}`,
				newT: func() any { return new(api.CreateUploadRequest) },
			},
			{
				name: "null_for_scalar_and_slice",
				body: `{"photo_ids":null}`,
				newT: func() any { return new(api.GetPhotoSummariesRequest) },
			},
			{
				name: "top_level_null",
				body: `null`,
				newT: func() any { return new(api.SearchPhotosRequest) },
			},
			{
				name: "large_int64_above_2_53",
				body: `{"photo_ids":[9007199254740993,9223372036854775807]}`,
				newT: func() any { return new(api.GetPhotoSummariesRequest) },
			},
			{
				name: "large_int64_overflow",
				body: `{"photo_ids":[9223372036854775808]}`,
				newT: func() any { return new(api.GetPhotoSummariesRequest) },
			},
			{
				name: "float_in_int_field_names_field",
				body: `{"rating":3.5}`,
				newT: func() any { return new(api.UpdatePhotosRequest) },
			},
			{
				name: "string_in_int_field_names_field",
				body: `{"rating":"five"}`,
				newT: func() any { return new(api.UpdatePhotosRequest) },
			},
			{
				name: "object_in_slice_field_names_field",
				body: `{"photo_ids":{"a":1}}`,
				newT: func() any { return new(api.GetPhotoSummariesRequest) },
			},
			{
				name: "bool_in_int_pointer_names_field",
				body: `{"limit":true}`,
				newT: func() any { return new(api.SearchPhotosRequest) },
			},
			{
				name: "number_in_string_field_names_field",
				body: `{"file_name":123}`,
				newT: func() any { return new(api.CreateUploadRequest) },
			},
			{
				name: "trailing_json_value",
				body: `{"file_name":"a.arw"} {"file_name":"b.arw"}`,
				newT: func() any { return new(api.CreateUploadRequest) },
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				oldTarget := tc.newT()
				newTarget := tc.newT()
				oldErr := legacyDecodeJSON(tc.body, oldTarget)
				newErr := decodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body)), newTarget)
				if (oldErr == nil) != (newErr == nil) {
					t.Fatalf("error presence mismatch: old=%v new=%v", oldErr, newErr)
				}
				if oldErr != nil {
					if oldErr.Error() != newErr.Error() {
						t.Fatalf("error text mismatch:\n old: %s\n new: %s", oldErr.Error(), newErr.Error())
					}
					return
				}
				if !reflect.DeepEqual(oldTarget, newTarget) {
					t.Fatalf("decoded value mismatch:\n old: %#v\n new: %#v", oldTarget, newTarget)
				}
			})
		}
	})
}
