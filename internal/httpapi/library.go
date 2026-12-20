package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
	"github.com/sinkerine/yeuta/internal/dbdiag"
)

func RegisterLibrary(mux *http.ServeMux, library *app.Library) {
	registerUseCase(mux, "POST /api/v1/photos/summaries", jsonRequest[api.GetPhotoSummariesRequest], library.GetPhotoSummaries)
	registerUseCase(mux, "GET /api/v1/photos/{id}", func(_ http.ResponseWriter, r *http.Request) (api.GetPhotoRequest, error) { return photoRequest(r) }, library.GetPhoto)
	mux.HandleFunc("GET /api/v1/photos/{id}/thumbnail", func(w http.ResponseWriter, r *http.Request) {
		req, err := photoRequest(r)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		result, err := library.GetThumbnail(r.Context(), req)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", result.ContentType)
		// ID URLs can resolve to different bytes after ingest; revalidate each use.
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(result.Data)))
		http.ServeContent(w, r, "thumbnail.jpg", time.Time{}, bytes.NewReader(result.Data))
	})
	registerUseCase(mux, "GET /api/v1/folders", func(_ http.ResponseWriter, r *http.Request) (api.ListLibraryFoldersRequest, error) {
		return folderRequest(r)
	}, library.ListLibraryFolders)
	registerUseCase(mux, "POST /api/v1/folders/update", jsonRequest[api.UpdateLibraryFolderRequest], library.UpdateLibraryFolder)
	registerUseCase(mux, "GET /api/v1/equipment", func(http.ResponseWriter, *http.Request) (api.ListEquipmentRequest, error) {
		return api.ListEquipmentRequest{}, nil
	}, library.ListEquipment)
	registerUseCase(mux, "POST /api/v1/equipment/reload", jsonRequest[api.ReloadEquipmentRequest], library.ReloadEquipment)
	registerUseCase(mux, "GET /api/v1/jobs", func(_ http.ResponseWriter, r *http.Request) (api.ListJobsRequest, error) {
		var req api.ListJobsRequest
		if state := r.URL.Query().Get("state"); state != "" {
			value := api.JobState(state)
			req.State = &value
		}
		return req, nil
	}, library.ListJobs)
	registerUseCase(mux, "GET /api/v1/jobs/{id}", func(_ http.ResponseWriter, r *http.Request) (api.GetJobRequest, error) {
		var req api.GetJobRequest
		id, err := readID(r)
		if err != nil {
			return req, err
		}
		req.JobID = id
		if raw := r.URL.Query().Get("offset"); raw != "" {
			req.Offset, err = strconv.Atoi(raw)
			if err != nil {
				return req, api.Error{Code: api.InvalidArgument, Message: "offset must be an integer"}
			}
		}
		return req, nil
	}, library.GetJob)
	registerUseCase(mux, "POST /api/v1/jobs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) (api.CancelJobRequest, error) {
		id, err := readID(r)
		if err != nil {
			return api.CancelJobRequest{}, err
		}
		req, err := jsonRequest[api.WriteRequest](w, r)
		return api.CancelJobRequest{WriteRequest: req, JobID: id}, err
	}, library.CancelJob)
}

func registerUseCase[Request, Result any](mux *http.ServeMux, pattern string, decode func(http.ResponseWriter, *http.Request) (Request, error), run func(context.Context, Request) (Result, error)) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		req, err := decode(w, r)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		result, err := run(r.Context(), req)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, result)
	})
}

func jsonRequest[T any](w http.ResponseWriter, r *http.Request) (T, error) {
	var req T
	err := decodeJSON(w, r, &req)
	return req, err
}

func writeLibraryError(w http.ResponseWriter, r *http.Request, err error) {
	w.Header().Set("Cache-Control", "no-store")
	var reply api.Error
	if errors.As(err, &reply) {
		writeError(w, reply)
		return
	}
	slog.Warn("library request failed", "route", r.Pattern, "error", dbdiag.Cause(err))
	writeErrorStatus(w, http.StatusServiceUnavailable, api.Error{Code: api.Unavailable, Message: "library catalog is temporarily unavailable"})
}

func readID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, api.Error{Code: api.InvalidArgument, Message: "id must be a positive integer"}
	}
	return id, nil
}

func photoRequest(r *http.Request) (api.GetPhotoRequest, error) {
	id, err := readID(r)
	return api.GetPhotoRequest{PhotoID: id}, err
}

func folderRequest(r *http.Request) (api.ListLibraryFoldersRequest, error) {
	q := r.URL.Query()
	if !q.Has("root") && !q.Has("path") && !q.Has("recursive") {
		return api.ListLibraryFoldersRequest{}, nil
	}
	if !q.Has("path") {
		return api.ListLibraryFoldersRequest{}, api.Error{Code: api.InvalidArgument, Message: "folder.path is required; use an empty string for the root"}
	}
	ref := api.FolderRef{Root: q.Get("root"), Path: q.Get("path")}
	if q.Has("recursive") {
		value, err := strconv.ParseBool(q.Get("recursive"))
		if err != nil {
			return api.ListLibraryFoldersRequest{}, api.Error{Code: api.InvalidArgument, Message: "recursive must be a boolean"}
		}
		ref.Recursive = value
	}
	return api.ListLibraryFoldersRequest{Folder: &ref}, nil
}
