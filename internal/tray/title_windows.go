package tray

// Reinsert the command at its original position. In fyne/systray v1.12.2
// SetTitle on a hidden Windows item inserts it with the same ID and channel.
func UpdateTitle(item *MenuItem, title string) {
	item.Hide()
	item.SetTitle(title)
}
