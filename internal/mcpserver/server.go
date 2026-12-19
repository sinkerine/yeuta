// Package mcpserver adapts Yeuta use cases to stateless Streamable HTTP.
package mcpserver

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
	"github.com/sinkerine/yeuta/internal/dbdiag"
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
	var variants []api.ActionVariant
	switch any(new(T)).(type) {
	case *api.UpdateTagRequest:
		variants = api.TagActionVariants()
	case *updateCollectionArgs:
		variants = api.CollectionActionVariants()
	}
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
		if len(variants) > 0 {
			var action, kind string
			if raw, ok := fields["action"]; ok {
				if err := json.Unmarshal(raw, &action); err != nil {
					return toolError(invalid("action must be a string")), nil
				}
			}
			if raw, ok := fields["kind"]; ok {
				if err := json.Unmarshal(raw, &kind); err != nil {
					return toolError(invalid("kind must be a string")), nil
				}
			}
			if err := api.ValidateActionFields(variants, action, kind, func(key string) bool { _, ok := fields[key]; return ok }); err != nil {
				return toolError(err), nil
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
			return reportToolError(ctx, name, err), nil
		}
		if result, ok := output.(*mcp.CallToolResult); ok {
			return result, nil
		}
		body, err := json.Marshal(output)
		if err != nil {
			return reportToolError(ctx, name, err), nil
		}
		return structured(body, false), nil
	})
}

func reportToolError(ctx context.Context, name string, err error) *mcp.CallToolResult {
	var known api.Error
	if ctx.Err() == nil && !errors.Is(err, context.Canceled) && !errors.As(err, &known) {
		slog.ErrorContext(ctx, "MCP tool failed", "tool", name, "cause", dbdiag.SafeCause(err))
	}
	return toolError(err)
}

func toolError(err error) *mcp.CallToolResult {
	var reply api.Error
	if !errors.As(err, &reply) {
		reply = api.Error{Code: api.Unavailable, Message: "request could not be completed"}
	}
	body, marshalErr := json.Marshal(api.ErrorResponse{Error: reply})
	if marshalErr != nil {
		body = []byte(`{"error":{"code":"unavailable","message":"request could not be completed","details":null}}`)
	}
	return structured(body, true)
}

func structured(body []byte, isError bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}, StructuredContent: json.RawMessage(body), IsError: isError}
}

func addRead[T, R any](server *mcp.Server, name, description string, run func(context.Context, T) (R, error)) {
	addTool(server, name, description, readOnly, func(ctx context.Context, input T) (any, error) { return run(ctx, input) })
}
