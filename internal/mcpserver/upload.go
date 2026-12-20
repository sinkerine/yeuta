package mcpserver

import (
	"context"
	"net/http"
	"net/url"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
)

func registerUpload(s *mcp.Server, uploads *app.Uploads, allowedOrigins []string) {
	origins := slices.Clone(allowedOrigins)
	addTool(s, "create_upload", "Reserve an absolute upload_url; PUT one original as the raw request body to that URL. This does not upload bytes until the PUT. No dry run or undo operation; abandon the ticket if not needed.", write, func(ctx context.Context, req api.CreateUploadRequest) (any, error) {
		request, ok := ctx.Value(requestKey{}).(*http.Request)
		if !ok {
			return nil, api.Error{Code: api.Unavailable, Message: "upload endpoint is unavailable"}
		}
		base := uploadBase(request, origins)
		result, err := uploads.CreateUpload(ctx, req)
		if err != nil {
			return nil, err
		}
		return api.CreateUploadResult{UploadURL: base.ResolveReference(&url.URL{Path: result.UploadURL}).String()}, nil
	})
}

func uploadBase(r *http.Request, origins []string) *url.URL {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	// With no Origin (the usual case for agents), use the configured origin of
	// this authority. Never let a forwarding header change the upload authority.
	var configured string
	for _, origin := range origins {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Host != r.Host || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			continue
		}
		if configured == "" {
			configured = parsed.Scheme
		}
		if origin == r.Header.Get("Origin") {
			configured = parsed.Scheme
			break
		}
	}
	if configured != "" {
		scheme = configured
	}
	return &url.URL{Scheme: scheme, Host: r.Host}
}
