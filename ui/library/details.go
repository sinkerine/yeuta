package library

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func Details(_ *Model) {
	ui.Text("Details").Style(style.FontSize(17), style.FontWeight(style.Bold))
	ui.Text("Select a photo").Style(style.TextColor(style.Palette.TextMuted))
}
