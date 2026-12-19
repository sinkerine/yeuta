//go:build !js

package main

import (
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/ui/library"
)

// installFileDrops configures the native path-to-stream adapter.
func installFileDrops(_ *client.Client, _ *library.FileDrops) func() { return func() {} }
