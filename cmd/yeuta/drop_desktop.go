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
			files = append(files, library.DroppedFile{
				Name:     filepath.Base(path),
				Size:     -1,
				Validate: func() error { return validateDroppedFile(path) },
				Put: func(ctx context.Context, ticket string) (api.UploadResult, error) {
					info, err := statRegularFile(path)
					if err != nil {
						return api.UploadResult{}, err
					}
					f, err := os.Open(path)
					if err != nil {
						return api.UploadResult{}, fmt.Errorf("cannot open dropped file")
					}
					defer func() { _ = f.Close() }()
					return c.PutUpload(ctx, ticket, f, info.Size())
				},
			})
		}
		return files
	}
	return func() { drops.NativeFiles = nil }
}

func statRegularFile(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("cannot access dropped file")
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	return info, nil
}

func validateDroppedFile(path string) error {
	if _, err := statRegularFile(path); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("cannot open dropped file")
	}
	_ = f.Close()
	return nil
}
