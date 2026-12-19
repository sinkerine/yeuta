//go:build !js

package main

import "testing"

func TestPersistentClientIDKeepsFirstIdentity(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("HOME", config)
	t.Setenv("APPDATA", config)
	for _, candidate := range []string{"original-client", "restart-client"} {
		if id, err := persistentClientID(candidate); err != nil || id != "original-client" {
			t.Fatalf("candidate %q got ID %q, error %v", candidate, id, err)
		}
	}
}
