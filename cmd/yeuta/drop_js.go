package main

import (
	"context"
	"strings"
	"syscall/js"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/ui/library"
)

// installFileDrops owns the capture listener and its removal for this window.
func installFileDrops(c *client.Client, drops *library.FileDrops) func() {
	global := js.Global()
	doc := global.Get("document")
	listener := js.FuncOf(func(_ js.Value, args []js.Value) any {
		event := args[0]
		dt := event.Get("dataTransfer")
		if dt.IsNull() || dt.IsUndefined() {
			return nil
		}
		types := dt.Get("types")
		if types.IsNull() || types.IsUndefined() || !types.Call("includes", "Files").Bool() {
			return nil
		}
		event.Call("preventDefault")
		canvas := event.Get("target")
		if !strings.EqualFold(canvas.Get("tagName").String(), "canvas") {
			return nil
		}
		event.Call("stopImmediatePropagation")
		rect := canvas.Call("getBoundingClientRect")
		at := ui.Point{X: float32(event.Get("clientX").Float() - rect.Get("left").Float()), Y: float32(event.Get("clientY").Float() - rect.Get("top").Float())}
		list := dt.Get("files")
		files := make([]library.DroppedFile, 0, list.Length())
		for i := 0; i < list.Length(); i++ {
			file := list.Index(i)
			files = append(files, library.DroppedFile{Name: file.Get("name").String(), Size: int64(file.Get("size").Float()), Put: func(ctx context.Context, ticket string) (api.UploadResult, error) {
				return c.PutUpload(ctx, ticket, file)
			}})
		}
		// mygo must end the drag, but its drop handler would read each File into wasm.
		canvas.Call("dispatchEvent", global.Get("DragEvent").New("dragleave", map[string]any{"dataTransfer": dt, "bubbles": true}))
		go mygo.RunOnMain(func() { drops.Deliver(at, files) })
		return nil
	})
	doc.Call("addEventListener", "drop", listener, true)
	return func() { doc.Call("removeEventListener", "drop", listener, true); listener.Release() }
}
