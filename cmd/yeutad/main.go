package main

import (
	"context"
	"flag"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func main() {
	defaultConfig := "server.toml"
	if dir, err := os.UserConfigDir(); err == nil {
		defaultConfig = filepath.Join(dir, "yeuta", defaultConfig)
	}
	filename := flag.String("config", defaultConfig, "server configuration TOML")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serveConfig(ctx, *filename); err != nil {
		slog.Error("yeutad stopped", "error", err)
		os.Exit(1)
	}
}

func serveConfig(ctx context.Context, filename string) error {
	cfg, err := loadConfig(filename)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	return runServer(ctx, cfg, listener)
}
