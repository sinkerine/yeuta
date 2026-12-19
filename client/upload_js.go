package client

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"syscall/js"

	"github.com/sinkerine/yeuta/api"
)

// PutUpload passes a browser File directly to fetch. The js/wasm net/http
// request path would copy an io.Reader into wasm memory before uploading.
// Call from a Go goroutine, not a synchronous JavaScript callback.
func (c *Client) PutUpload(ctx context.Context, ticket string, file js.Value) (api.UploadResult, error) {
	var result api.UploadResult
	if err := validateUploadTicket(ticket); err != nil {
		return result, err
	}
	if file.Type() != js.TypeObject || !file.InstanceOf(js.Global().Get("File")) {
		return result, errors.New("upload requires a browser File")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	controller := js.Global().Get("AbortController").New()
	abort := func() { controller.Call("abort") }
	options := map[string]any{
		"method": "PUT", "body": file, "signal": controller.Get("signal"), "redirect": "error",
		"headers": map[string]any{api.HTTPSourceHeader: c.source, "Accept": "application/json", "Content-Type": "application/octet-stream"},
	}
	response, err := awaitUpload(ctx, js.Global().Call("fetch", c.origin+ticket, options), abort)
	if err != nil {
		return result, err
	}
	raw, err := awaitUpload(ctx, response.Call("text"), abort)
	if err != nil {
		return result, err
	}
	body := strings.NewReader(raw.String())
	if status := response.Get("status").Int(); status != http.StatusOK {
		return result, decodeError(body, status)
	}
	err = decode(body, &result)
	return result, err
}

func awaitUpload(ctx context.Context, promise js.Value, abort func()) (js.Value, error) {
	type outcome struct {
		value js.Value
		err   error
	}
	settled := make(chan outcome, 1)
	good := js.FuncOf(func(_ js.Value, args []js.Value) any { settled <- outcome{value: args[0]}; return nil })
	bad := js.FuncOf(func(_ js.Value, args []js.Value) any {
		settled <- outcome{err: errors.New(args[0].Call("toString").String())}
		return nil
	})
	defer good.Release()
	defer bad.Release()
	promise.Call("then", good, bad)
	select {
	case reply := <-settled:
		return reply.value, reply.err
	case <-ctx.Done():
		abort()
		// The callback must remain live until fetch or body reading acknowledges abort.
		<-settled
		return js.Undefined(), ctx.Err()
	}
}
