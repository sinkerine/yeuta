//go:build !js

package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
)

func serverOrigin() (string, string) {
	server := flag.String("server", "http://127.0.0.1:8484", "yeutad HTTP or HTTPS origin")
	flag.Parse()
	return *server, "desktop"
}

func persistentClientID(candidate string) (string, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(config, "yeuta")
	path := filepath.Join(dir, "desktop-client-id")
	read := func() (string, error) {
		value, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		if id := strings.TrimSpace(string(value)); id != "" {
			return id, nil
		}
		return "", errors.New("empty desktop client identity")
	}
	if id, err := read(); !errors.Is(err, os.ErrNotExist) {
		return id, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, "desktop-client-id-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.WriteString(candidate + "\n")
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	// Publish without replacing an identity another window just created.
	if err := os.Link(file.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	return read()
}
