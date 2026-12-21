package main

import (
	"log"
	"os"

	"path/filepath"
)

func logPath() string { return filepath.Join(configDir(), "cmproxy-log.txt") }

func initLogging() {
	p := logPath()
	if st, err := os.Stat(p); err == nil && st.Size() > 1<<20 {
		_ = os.Remove(p)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	log.SetOutput(f)
	log.SetFlags(log.LstdFlags)
}
