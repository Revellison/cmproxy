package main

import (
	"golang.org/x/sys/windows"
	"log"
)

func openPath(path string) {
	folder, err := windows.UTF16PtrFromString(path)
	if err == nil {
		err = windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), folder, nil, nil, windows.SW_SHOWNORMAL)
	}
	if err != nil {
		log.Printf("openPath: %v", err)
		notify(appTitle, "Не удалось открыть папку: "+path)
	}
}
