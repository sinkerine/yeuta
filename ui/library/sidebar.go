package library

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func Sidebar(model *Model) { SidebarWithNavigation(model, NewDetailsNavigation(), &FileDrops{}) }

func SidebarWithNavigation(_ *Model, navigation *DetailsNavigation, _ *FileDrops) {
	ui.Text("Library").Style(style.FontSize(17), style.FontWeight(style.Bold))
	ui.Button("Browse folders").OnClick(navigation.ShowFolders)
	ui.Button("View equipment").OnClick(navigation.ShowEquipment)
	ui.Button("Browse jobs").OnClick(func() { navigation.ShowJobs(0) })
}
