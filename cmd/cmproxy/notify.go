package main

import (
	"log"

	"github.com/gen2brain/beeep"
)

func init() { beeep.AppName = appName }

func notify(title, msg string) {
	go func() {
		if err := beeep.Notify(title, msg, ""); err != nil {
			log.Printf("notify: %v", err)
		}
	}()
}
