//go:build !windows

package main

import (
	"os"

	autostart "github.com/emersion/go-autostart"
)

func autoApp() *autostart.App {
	exe, _ := os.Executable()
	return &autostart.App{Name: appName, DisplayName: appTitle, Exec: []string{exe}}
}

func autostartEnabled() bool { return autoApp().IsEnabled() }

func setAutostart(on bool) error {
	a := autoApp()
	if on {
		return a.Enable()
	}
	return a.Disable()
}
