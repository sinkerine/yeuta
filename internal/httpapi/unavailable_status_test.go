package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func TestUnavailableStatusSeparation(t *testing.T) {
	t.Run("use_case_api_unavailable_returns_409", func(t *testing.T) {
		f := newLibraryHTTPFixture(t)
		// Remove the root directory so UpdateLibraryFolder returns api.Error{Code: api.Unavailable}.
		if err := os.RemoveAll(f.dir); err != nil {
			t.Fatal(err)
		}
		var got api.ErrorResponse
		f.json(t, http.MethodPost, "/folders/update", `{"client_name":"test","folder":{"root":"photos","path":"."},"action":"watch"}`, http.StatusConflict, &got)
		if got.Error.Code != api.Unavailable {
			t.Fatalf("code = %q, want unavailable", got.Error.Code)
		}
	})

	t.Run("library_and_upload_infrastructure_errors_return_503", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/photos/1", nil)
		wLib := httptest.NewRecorder()
		writeLibraryError(wLib, r, errors.New("connection refused"))
		var libErr api.ErrorResponse
		if err := json.Unmarshal(wLib.Body.Bytes(), &libErr); err != nil || wLib.Code != http.StatusServiceUnavailable || libErr.Error.Code != api.Unavailable {
			t.Fatalf("library outage: status=%d body=%s err=%v", wLib.Code, wLib.Body.String(), err)
		}

		wUp := httptest.NewRecorder()
		writeUploadError(wUp, errors.New("connection refused"))
		var upErr api.ErrorResponse
		if err := json.Unmarshal(wUp.Body.Bytes(), &upErr); err != nil || wUp.Code != http.StatusServiceUnavailable || upErr.Error.Code != api.Unavailable {
			t.Fatalf("upload outage: status=%d body=%s err=%v", wUp.Code, wUp.Body.String(), err)
		}

		// Domain api.Error{Code: api.Unavailable} on upload still returns 409.
		wUpDomain := httptest.NewRecorder()
		writeUploadError(wUpDomain, api.Error{Code: api.Unavailable, Message: "upload target offline"})
		var upDomainErr api.ErrorResponse
		if err := json.Unmarshal(wUpDomain.Body.Bytes(), &upDomainErr); err != nil || wUpDomain.Code != http.StatusConflict || upDomainErr.Error.Code != api.Unavailable {
			t.Fatalf("upload domain unavailable: status=%d body=%s err=%v", wUpDomain.Code, wUpDomain.Body.String(), err)
		}
	})

	t.Run("reconnecting_sse_listener_returns_503", func(t *testing.T) {
		dsn := testdb.Open(t)
		changes, err := catalog.StartChangeListener(t.Context(), dsn+"&application_name=yeuta-unavail-test")
		if err != nil {
			t.Fatal(err)
		}
		changes.Close()
		server := NewServer("127.0.0.1:0", []string{"library.test"}, nil, func(mux *http.ServeMux) {
			RegisterEvents(mux, changes)
		})
		req := httptest.NewRequest(http.MethodGet, "http://library.test/api/v1/events", nil)
		w := httptest.NewRecorder()
		server.ServeHTTP(w, req)
		var got api.ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusServiceUnavailable || got.Error.Code != api.Unavailable || !strings.Contains(got.Error.Message, "reconnecting") {
			t.Fatalf("reconnecting SSE: status=%d body=%s err=%v", w.Code, w.Body.String(), err)
		}
	})
}
