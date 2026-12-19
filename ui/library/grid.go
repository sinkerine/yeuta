package library

import (
	"fmt"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func Grid(model *Model) {
	ui.Text("Photos").Style(style.FontSize(19), style.FontWeight(style.Bold))
	ui.Text(func() string {
		s := model.State()
		if s.SearchError != "" {
			return "Could not load photos: " + s.SearchError
		}
		if s.Searching && !s.Loaded && len(s.OrderedIDs) == 0 {
			return "Loading photos…"
		}
		if !s.Loaded && len(s.OrderedIDs) == 0 {
			return "Waiting for the library"
		}
		if s.Total == 0 {
			return "No photos in the library"
		}
		if s.Total == 1 {
			return "1 photo"
		}
		return fmt.Sprintf("%d photos", s.Total)
	}).Style(style.TextColor(style.Palette.TextMuted))
}
