package main

// backendAddr — реальный сервер в РФ (только IP:порт, не домен!).
// Домен нельзя: hosts подменяет cmcraft.su на 127.0.0.1, и туннель закольцуется.
// Можно переопределить при сборке:
//
//	go build -ldflags "-X main.backendAddr=1.2.3.4:25565"
var backendAddr = "94.26.229.202:25565"

const (
	appName      = "cmproxy"
	appTitle     = "cmproxy"
	hostName     = "cmcraft.su" // домен, который вводит игрок (подменяется в hosts)
	localPort    = 25565        // локальный порт листенера
	instanceAddr = "127.0.0.1:45999"
)
