package icons

import (
	"embed"
	"runtime"
)

//go:embed *.png *.ico
var files embed.FS

func Load(name string) []byte {
	ext := ".png"
	if runtime.GOOS == "windows" {
		ext = ".ico"
	}
	b, err := files.ReadFile(name + ext)
	if err != nil {
		panic(err)
	}
	return b
}
