package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
)

func RegisterOrganize(mux *http.ServeMux, l *app.Library) {
	handleOrganize(mux, "POST /api/v1/photos/search", func(w http.ResponseWriter, r *http.Request) {
		req, err := jsonRequest[api.SearchPhotosRequest](w, r)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		if req.Limit != nil || req.Offset != 0 {
			result, err := l.SearchPhotos(r.Context(), req)
			if err != nil {
				writeLibraryError(w, r, err)
				return
			}
			writeOrganize(w, result)
			return
		}
		result, err := l.SearchPhotoIDs(r.Context(), req.Filter, req.Sort)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", api.PhotoSearchStreamMediaType)
		w.Header().Set("Cache-Control", "no-store")
		controller := http.NewResponseController(w)
		enc := json.NewEncoder(w)
		for offset := 0; offset == 0 || offset < result.Total; offset += api.PhotoSearchPartSize {
			ids := result.PhotoIDs[offset:min(result.Total, offset+api.PhotoSearchPartSize)]
			if ids == nil {
				ids = []int64{}
			}
			if err := enc.Encode(api.PhotoSearchPart{Offset: offset, Total: result.Total, PhotoIDs: ids}); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}
		}
	})
	handleOrganize(mux, "POST /api/v1/photos/facets", func(w http.ResponseWriter, r *http.Request) {
		req, err := jsonRequest[api.GetFilterValuesRequest](w, r)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		result, err := l.GetFilterValues(r.Context(), req)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		writeOrganize(w, result)
	})
	registerOrganizeWrite(mux, "POST /api/v1/photos/update", func(r *http.Request, req api.UpdatePhotosRequest, source string) (any, error) {
		offset, err := queryInt(r, "offset", 0)
		if err != nil {
			return nil, err
		}
		result, err := l.UpdatePhotos(r.Context(), req, source, offset)
		return result.WireResult(), err
	})
	registerOrganizeWrite(mux, "POST /api/v1/photos/lens-profile", func(r *http.Request, req api.SetLensProfileRequest, source string) (any, error) {
		offset, err := queryInt(r, "offset", 0)
		if err != nil {
			return nil, err
		}
		result, err := l.SetLensProfile(r.Context(), req, source, offset)
		return result.WireResult(), err
	})
	handleOrganize(mux, "GET /api/v1/tags", func(w http.ResponseWriter, r *http.Request) {
		result, err := l.ListTags(r.Context())
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		writeOrganize(w, result)
	})
	registerOrganizeWrite(mux, "POST /api/v1/tags/update", func(r *http.Request, req api.UpdateTagRequest, source string) (any, error) {
		return l.UpdateTag(r.Context(), req, source)
	})
	handleOrganize(mux, "GET /api/v1/collections", func(w http.ResponseWriter, r *http.Request) {
		result, err := l.ListCollections(r.Context())
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		writeOrganize(w, result)
	})
	registerOrganizeWrite(mux, "POST /api/v1/collections/update", func(r *http.Request, req api.UpdateCollectionRequest, source string) (any, error) {
		offset, err := queryInt(r, "offset", 0)
		if err != nil {
			return nil, err
		}
		result, err := l.UpdateCollection(r.Context(), req, source, offset)
		if result.Target != nil {
			return result.Target.WireResult(), err
		}
		return result.UpdateCollectionResult, err
	})
	handleOrganize(mux, "GET /api/v1/operations", func(w http.ResponseWriter, r *http.Request) {
		cursor, err := queryInt64(r, "before_id", 0)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		limit, err := queryInt(r, "limit", api.DefaultOperationPageSize)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		result, err := l.ListOperations(r.Context(), cursor, limit)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		writeOrganize(w, api.ListOperationsResult{Operations: result})
	})
	registerOrganizeWrite(mux, "POST /api/v1/operations/{id}/undo", func(r *http.Request, req api.UndoOperationRequest, source string) (any, error) {
		id, err := readID(r)
		if err != nil {
			return nil, err
		}
		if req.UndoOperationID != 0 && req.UndoOperationID != id {
			return nil, api.Error{Code: api.InvalidArgument, Message: "body id must match the operation path"}
		}
		return l.UndoOperation(r.Context(), req.WriteRequest, source, id, req.Redo, l.OperationStore)
	})
}

func handleOrganize(mux *http.ServeMux, pattern string, handle http.HandlerFunc) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if _, err := organizeSource(r); err != nil {
			writeLibraryError(w, r, err)
			return
		}
		handle(w, r)
	})
}

func registerOrganizeWrite[T any](mux *http.ServeMux, pattern string, run func(*http.Request, T, string) (any, error)) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		source, err := organizeSource(r)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		req, err := jsonRequest[T](w, r)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		result, err := run(r, req, source)
		if err != nil {
			writeLibraryError(w, r, err)
			return
		}
		writeOrganize(w, result)
	})
}

func organizeSource(r *http.Request) (string, error) {
	values := r.Header.Values(api.HTTPSourceHeader)
	if len(values) == 0 {
		return "web", nil
	}
	if len(values) == 1 && (values[0] == "web" || values[0] == "desktop") {
		return values[0], nil
	}
	return "", api.Error{Code: api.InvalidArgument, Message: api.HTTPSourceHeader + " must be web or desktop"}
}

func queryInt64(r *http.Request, key string, fallback int64) (int64, error) {
	values, ok := r.URL.Query()[key]
	if !ok {
		return fallback, nil
	}
	if len(values) == 1 {
		if value, err := strconv.ParseInt(values[0], 10, 64); err == nil && value >= 0 {
			return value, nil
		}
	}
	return 0, api.Error{Code: api.InvalidArgument, Message: key + " must be a nonnegative integer"}
}

func queryInt(r *http.Request, key string, fallback int) (int, error) {
	values, ok := r.URL.Query()[key]
	if !ok {
		return fallback, nil
	}
	if len(values) == 1 {
		if value, err := strconv.Atoi(values[0]); err == nil && value >= 0 {
			return value, nil
		}
	}
	return 0, api.Error{Code: api.InvalidArgument, Message: key + " must be a nonnegative integer"}
}

func writeOrganize(w http.ResponseWriter, result any) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, result)
}
