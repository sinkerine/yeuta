package httpapi

import (
	"net/http"
	"slices"

	"github.com/sinkerine/yeuta/api"
)

func checkHostAndOrigin(hosts, origins []string, next http.Handler) http.Handler {
	hosts, origins = slices.Clone(hosts), slices.Clone(origins)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "" || !slices.Contains(hosts, r.Host) {
			writeError(w, api.Error{Code: api.ForbiddenOrigin, Message: "Host is not allowed"})
			return
		}
		// An Origin header has one value. An opaque origin identifies no
		// trusted site even if "null" is accidentally placed in the allowlist.
		values := r.Header.Values("Origin")
		if len(values) != 0 && (len(values) != 1 || values[0] == "" || values[0] == "null" || !slices.Contains(origins, values[0])) {
			writeError(w, api.Error{Code: api.ForbiddenOrigin, Message: "Origin is not allowed"})
			return
		}
		next.ServeHTTP(w, r)
	})
}
