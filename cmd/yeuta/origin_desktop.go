//go:build !js

package main

import "flag"

func serverOrigin() (string, string) {
	server := flag.String("server", "http://127.0.0.1:8484", "yeutad HTTP or HTTPS origin")
	flag.Parse()
	return *server, "desktop"
}
