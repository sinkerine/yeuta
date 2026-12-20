package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
	"github.com/sinkerine/yeuta/internal/dbdiag"
)

// RegisterUploads installs the create and raw-body upload routes on the trusted mux.
func RegisterUploads(mux *http.ServeMux, uploads *app.Uploads) {
	mux.HandleFunc("POST /api/v1/uploads", func(w http.ResponseWriter, r *http.Request) {
		var request api.CreateUploadRequest
		if err := decodeJSON(w, r, &request); err != nil {
			writeUploadError(w, err)
			return
		}
		result, err := uploads.CreateUpload(r.Context(), request)
		if err != nil {
			writeUploadError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, result)
	})
	mux.HandleFunc("PUT /api/v1/uploads/{token}", func(w http.ResponseWriter, r *http.Request) {
		result, err := uploads.PutUpload(r.Context(), r.PathValue("token"), r.Body, r.ContentLength)
		if err != nil {
			writeUploadError(w, err)
			return
		}
		writeJSON(w, result)
	})
}

func writeJSON(w http.ResponseWriter, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func writeUploadError(w http.ResponseWriter, err error) {
	var reply api.Error
	if errors.As(err, &reply) {
		if reply.Code == api.Unavailable {
			slog.Warn("upload request failed", "error", dbdiag.Cause(err))
		}
		writeError(w, reply)
		return
	}
	slog.Warn("upload request failed", "error", dbdiag.Cause(err))
	writeErrorStatus(w, http.StatusServiceUnavailable, api.Error{Code: api.Unavailable, Message: "upload request could not be completed"})
}
