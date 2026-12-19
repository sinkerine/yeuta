package main

import (
	"fmt"
	"syscall/js"
)

func serverOrigin() (string, string) {
	return js.Global().Get("location").Get("origin").String(), "web"
}

func persistentClientID(candidate string) (id string, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("browser storage unavailable: %v", failure)
		}
	}()
	const key = "yeuta-client-id"
	store := js.Global().Get("localStorage")
	if value := store.Call("getItem", key); !value.IsNull() && value.String() != "" {
		return value.String(), nil
	}
	store.Call("setItem", key, candidate)
	return candidate, nil
}
