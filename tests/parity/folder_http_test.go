package parity

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sinkerine/yeuta/api"
)

func TestHTTPFolderPathMustBeExplicit(t *testing.T) {
	f := newFixture(t)
	before := completeArgumentState(t, f)
	for _, folder := range []string{`{"root":"photos"}`, `{"root":"photos","path":null}`} {
		for _, tc := range []struct{ path, body string }{
			{"/folders/update", `{"client_name":"parity","client_id":"browser","action":"watch","folder":` + folder + `}`},
			{"/photos/search", `{"filter":{"version":1,"source":{"folder":` + folder + `}},"limit":1}`},
			{"/photos/facets", `{"filter":{"version":1,"source":{"folder":` + folder + `}},"field":"rating"}`},
			{"/photos/update", `{"client_name":"parity","client_id":"browser","rating":5,"target":{"folder":` + folder + `}}`},
			{"/photos/lens-profile", `{"client_name":"parity","client_id":"browser","profile_id":null,"target":{"folder":` + folder + `}}`},
			{"/collections/update", `{"client_name":"parity","client_id":"browser","action":"add","collection_id":2,"base_revision":3,"target":{"folder":` + folder + `}}`},
			{"/collections/update", `{"client_name":"parity","client_id":"browser","action":"create","kind":"smart","name":"root","filter":{"version":1,"source":{"folder":` + folder + `}}}`},
		} {
			t.Run(tc.path+folder, func(t *testing.T) {
				result := f.request(t, http.MethodPost, "/api/v1"+tc.path, []byte(tc.body), http.StatusBadRequest)
				contains(t, decode(t, result), object(t, `{"error":{"code":"invalid_argument"}}`))
				if !strings.Contains(string(result), "path") {
					t.Fatal(string(result))
				}
				equal(t, completeArgumentState(t, f), before)
			})
		}
	}
	result := f.request(t, http.MethodGet, "/api/v1/folders?root=photos", nil, http.StatusBadRequest)
	contains(t, decode(t, result), object(t, `{"error":{"code":"invalid_argument"}}`))
	equal(t, completeArgumentState(t, f), before)
	f.request(t, http.MethodGet, "/api/v1/folders?root=photos&path=", nil, http.StatusOK)
	f.request(t, http.MethodGet, "/api/v1/folders", nil, http.StatusOK)
	root := f.request(t, http.MethodPost, "/api/v1/folders/update", []byte(`{"client_name":"parity","client_id":"browser","action":"watch","folder":{"root":"photos","path":""}}`), http.StatusOK)
	contains(t, decode(t, root), object(t, `{"folder":{"path":".","watched":true}}`))
}

func TestHTTPStructuralCollectionUpdateRefusesOffset(t *testing.T) {
	f := newFixture(t)
	before := completeArgumentState(t, f)
	result := f.request(t, http.MethodPost, "/api/v1/collections/update?offset=1", []byte(`{"client_name":"parity","client_id":"browser","action":"rename","collection_id":2,"base_revision":3,"name":"Do not persist"}`), http.StatusBadRequest)
	contains(t, decode(t, result), object(t, `{"error":{"code":"`+string(api.InvalidArgument)+`","message":"rename does not accept offset"}}`))
	equal(t, completeArgumentState(t, f), before)
}
