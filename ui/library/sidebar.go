package library

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func Sidebar(_ *Model) {
	ui.Text("Library").Style(style.FontSize(17), style.FontWeight(style.Bold))
}
