package ui

import (
	"context"
	"testing"

	myui "github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/ui/library"
)

func TestShellShowsRegionsAndReconnectMessage(t *testing.T) {
	model := library.NewModel(context.Background(), nil, func(fn func()) { fn() })
	tester := myui.NewTester(Shell(model), 1100, 720)
	for _, text := range []string{"Library", "Filters", "Photos", "Details", "Connecting to server…"} {
		if !tester.HasText(text) {
			t.Fatalf("%q not found in %v", text, tester.Texts())
		}
	}
	model.HandleEvents(client.EventUpdate{State: client.Reconnecting})
	for _, text := range []string{"Reconnecting", "Cannot reach the server. Check that yeutad is running and that the address is correct."} {
		if !tester.HasText(text) {
			t.Fatalf("%q not found in %v", text, tester.Texts())
		}
	}
}

func TestLibrarySidebarMount(t *testing.T) {
	model := library.NewModel(t.Context(), nil, func(fn func()) { fn() })
	tester := myui.NewTester(func() { library.Sidebar(model) }, 184, 360)
	if !tester.HasText("Library") {
		t.Fatalf("sidebar heading not found in %v", tester.Texts())
	}
}
