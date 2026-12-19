// Package mcpserver adapts Yeuta use cases to stateless Streamable HTTP.
package mcpserver

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
)

const source = "mcp"

func Register(mux *http.ServeMux, library *app.Library, uploads *app.Uploads, allowedOrigins []string) {
	server := newServer()
	registerPhotos(server, library)
	registerOrganize(server, library)
	registerLibrary(server, library)
	registerJobs(server, library)
	registerUpload(server, uploads, allowedOrigins)
	mux.Handle("/mcp", streamable(server))
}

func newServer() *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: "yeuta", Version: "1"}, nil)
}

type requestKey struct{}

func streamable(server *mcp.Server) http.Handler {
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		MaxRequestBodyBytes:          1 << 20,
		PropagateRequestCancellation: true,
		DisableLocalhostProtection:   true, // The enclosing HTTP mux checks configured Host and Origin.
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, r)))
	})
}

var (
	readOnly                   = mcp.ToolAnnotations{ReadOnlyHint: true}
	write                      = mcp.ToolAnnotations{DestructiveHint: new(false)}
	idempotentDestructiveWrite = mcp.ToolAnnotations{DestructiveHint: new(true), IdempotentHint: true}
	destructiveWrite           = mcp.ToolAnnotations{DestructiveHint: new(true)}
)

func invalid(message string) api.Error { return api.Error{Code: api.InvalidArgument, Message: message} }

func addTool[T any](server *mcp.Server, name, description string, hints mcp.ToolAnnotations, run func(context.Context, T) (any, error)) {
	schema := inputSchema[T]()
	server.AddTool(&mcp.Tool{Name: name, Description: description, Annotations: &hints, InputSchema: schema}, func(ctx context.Context, call *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		raw := call.Params.Arguments
		if len(raw) == 0 {
			raw = json.RawMessage(`{}`)
		}
		var fields map[string]json.RawMessage
		if err := jsonv2.Unmarshal(raw, &fields); err != nil || fields == nil {
			return toolError(invalid("arguments must be a JSON object")), nil
		}
		for _, key := range schema.Required {
			value, present := fields[key]
			if !present || string(value) == "null" && key != "profile_id" {
				return toolError(invalid(key + " is required")), nil
			}
		}
		for _, key := range []string{"client_id", "source", "operation_id"} {
			if _, present := fields[key]; present {
				return toolError(invalid(key + " is not an MCP argument")), nil
			}
		}
		if schema.Properties["client_name"] != nil {
			var name string
			if err := json.Unmarshal(fields["client_name"], &name); err != nil || strings.TrimSpace(name) == "" {
				return toolError(invalid("client_name is required")), nil
			}
		}
		var input T
		if err := jsonv2.Unmarshal(raw, &input, jsonv2.RejectUnknownMembers(true)); err != nil {
			return toolError(invalid("invalid tool arguments: " + err.Error())), nil
		}
		if req, ok := ctx.Value(requestKey{}).(*http.Request); ok {
			// Legacy stateless requests cannot receive a cancellation notification in
			// the temporary session of the call. Use the POST lifetime for them too.
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(req.Context(), cancel)
			defer stop()
			if req.Context().Err() != nil {
				cancel()
			}
		}
		output, err := run(ctx, input)
		if err != nil {
			return toolError(err), nil
		}
		if result, ok := output.(*mcp.CallToolResult); ok {
			return result, nil
		}
		return structured(output, false), nil
	})
}

func toolError(err error) *mcp.CallToolResult {
	var reply api.Error
	if !errors.As(err, &reply) {
		reply = api.Error{Code: api.Unavailable, Message: "request could not be completed"}
	}
	return structured(api.ErrorResponse{Error: reply}, true)
}

func structured(value any, isError bool) *mcp.CallToolResult {
	body, err := json.Marshal(value)
	if err != nil {
		return toolError(err)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}, StructuredContent: json.RawMessage(body), IsError: isError}
}

func addRead[T, R any](server *mcp.Server, name, description string, run func(context.Context, T) (R, error)) {
	addTool(server, name, description, readOnly, func(ctx context.Context, input T) (any, error) { return run(ctx, input) })
}
