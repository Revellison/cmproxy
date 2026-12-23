package main

//go:generate go run github.com/akavel/rsrc@v0.10.2 -ico ../../packaging/icon.ico -arch amd64 -o icon_windows_amd64.syso

import (
	"fmt"
	"log"
	"net"
	"os"
	"runtime"

	systray "cmproxy/internal/tray"
)

func init() { runtime.LockOSThread() } // трей на macOS требует главный поток

func main() {
	platformStartup()
	// Привилегированный режим: запускается через UAC / osascript / pkexec.
	// Обрабатывается ДО single-instance, иначе упрёмся в замок основной копии.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--bind-web":
			os.Exit(webBindCLI(os.Args[2:]))
		case "--hosts-add":
			os.Exit(hostsCLI(true))
		case "--hosts-remove":
			os.Exit(hostsCLI(false))
		}
	}

	// Single-instance: порт-замок.
	lock, err := net.Listen("tcp4", instanceAddr)
	if err != nil {
		return // уже запущено
	}
	defer lock.Close()

	initLogging()
	if err := loadConfig(); err != nil {
		log.Printf("config: %v", err)
	}
	log.Printf("старт %s, backend=%s", appTitle, backendAddr)

	systray.Run(onReady, onExit)
}

func hostsCLI(add bool) int {
	if err := hostsSet(add); err != nil {
		fmt.Fprintln(os.Stderr, "hosts:", err)
		return 1
	}
	flushDNS()
	return 0
}
