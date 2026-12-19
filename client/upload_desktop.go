//go:build !js

package client

import (
	"context"
	"io"
	"net/http"

	"github.com/sinkerine/yeuta/api"
)

// PutUpload consumes the server's relative ticket path and streams a desktop
// reader. A raw, single-use upload is not replayed by the client.
func (c *Client) PutUpload(ctx context.Context, ticket string, body io.Reader, size int64) (api.UploadResult, error) {
	var result api.UploadResult
	if err := validateUploadTicket(ticket); err != nil {
		return result, err
	}
	res, err := c.request(ctx, "PUT", ticket, body, "application/octet-stream", "application/json", size)
	if err != nil {
		return result, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return result, responseError(res)
	}
	err = decode(res.Body, &result)
	return result, err
}
