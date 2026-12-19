//go:build !js

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/ui/library"
)

// installFileDrops configures the native path-to-stream adapter.
func installFileDrops(c *client.Client, drops *library.FileDrops) func() {
	drops.NativeFiles = func(paths []string) []library.DroppedFile {
		files := make([]library.DroppedFile, 0, len(paths))
		for _, path := range paths {
			files = append(files, library.DroppedFile{Name: filepath.Base(path), Size: -1, Put: func(ctx context.Context, ticket string) (api.UploadResult, error) {
				info, err := os.Stat(path)
				if err != nil {
					return api.UploadResult{}, fmt.Errorf("cannot access dropped file")
				}
				if !info.Mode().IsRegular() {
					return api.UploadResult{}, fmt.Errorf("not a regular file")
				}
				f, err := os.Open(path)
				if err != nil {
					return api.UploadResult{}, fmt.Errorf("cannot open dropped file")
				}
				defer func() { _ = f.Close() }()
				return c.PutUpload(ctx, ticket, f, info.Size())
			}})
		}
		return files
	}
	return func() { drops.NativeFiles = nil }
}
