//go:build !windows

package tray

func UpdateTitle(item *MenuItem, title string) { item.SetTitle(title) }
