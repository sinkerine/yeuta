package main

import "syscall/js"

func serverOrigin() (string, string) {
	return js.Global().Get("location").Get("origin").String(), "web"
}
