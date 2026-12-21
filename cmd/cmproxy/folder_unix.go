//go:build !windows

package main

import (
	"log"
	"os/exec"
	"runtime"
)

func openPath(p string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {

	case "darwin":
		cmd = exec.Command("open", p)
	default:
		cmd = exec.Command("xdg-open", p)
	}
	hide(cmd)
	if err := cmd.Start(); err != nil {
		log.Printf("openPath: %v", err)
		return
	}
	go cmd.Wait()
}
