package library

import (
	"context"

	"github.com/sinkerine/yeuta/api"
)

// Embed fakeClient in a lane-specific fake and override the methods used by
// that test. The embedded API can delegate other calls; if unset, unexpected
// calls fail rather than silently returning zero values.
type fakeClient struct {
	API
	searchPhotos func(context.Context, api.SearchPhotosRequest, func(api.PhotoSearchPart) error) error
}

func (f fakeClient) SearchPhotos(ctx context.Context, query api.SearchPhotosRequest, receive func(api.PhotoSearchPart) error) error {
	if f.searchPhotos != nil {
		return f.searchPhotos(ctx, query, receive)
	}
	return f.API.SearchPhotos(ctx, query, receive)
}
