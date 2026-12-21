//go:build !darwin || cgo

package tray

import "fyne.io/systray"

type MenuItem = systray.MenuItem

var (
	Run                 = systray.Run
	Quit                = systray.Quit
	SetIcon             = systray.SetIcon
	SetTooltip          = systray.SetTooltip
	SetOnTapped         = systray.SetOnTapped
	AddMenuItem         = systray.AddMenuItem
	AddMenuItemCheckbox = systray.AddMenuItemCheckbox
	AddSeparator        = systray.AddSeparator
)
