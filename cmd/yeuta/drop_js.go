package main

import (
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/ui/library"
)

// installFileDrops owns the capture listener and its removal for this window.
func installFileDrops(_ *client.Client, _ *library.FileDrops) func() { return func() {} }
