package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sinkerine/yeuta/internal/httpapi"
)

func TestLibraryRoutesRejectInvalidInput(t *testing.T) {
	handler := httpapi.NewServer("", []string{"library.test"}, nil, func(mux *http.ServeMux) { httpapi.RegisterLibrary(mux, nil) })
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/v1/photos/no"}, {"GET", "/api/v1/photos/no/thumbnail"},
		{"GET", "/api/v1/folders?recursive=bad"}, {"POST", "/api/v1/folders/update"},
		{"POST", "/api/v1/equipment/reload"}, {"GET", "/api/v1/jobs/no"}, {"POST", "/api/v1/jobs/no/cancel"},
	} {
		t.Run(route.method+route.path, func(t *testing.T) {
			req := httptest.NewRequest(route.method, "http://library.test"+route.path, nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("status = %d: %s", response.Code, response.Body)
			}
		})
	}
}
