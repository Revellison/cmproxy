package main

import (
	"cmproxy/internal/icons"
	"log"
	"sync"

	systray "cmproxy/internal/tray"
)

var (
	trayMu    sync.Mutex
	displayed State
	trayReady bool
	iconSet   map[State][]byte

	mToggle               *systray.MenuItem
	mAutoConn, mAutoStart *systray.MenuItem
	mFolder, mQuit        *systray.MenuItem
)

func onReady() {
	iconSet = map[State][]byte{
		Idle:       icons.Load("idle"),
		Connecting: icons.Load("connecting"),
		Connected:  icons.Load("connected"),
		Failed:     icons.Load("failed"),
	}
	c := getConfig()
	initial := startupState(c.AutoConnect)
	title, tip := trayText(initial, "")
	mToggle = systray.AddMenuItem(title, "")
	systray.AddSeparator()
	mAutoConn = systray.AddMenuItemCheckbox("Подключаться при запуске", "", c.AutoConnect)
	mAutoStart = systray.AddMenuItemCheckbox("Запускать с системой", "", autostartEnabled())
	systray.AddSeparator()
	mFolder = systray.AddMenuItem("Открыть папку приложения", "")
	mQuit = systray.AddMenuItem("Выход", "")

	trayMu.Lock()
	displayed = initial
	trayReady = true
	trayMu.Unlock()
	systray.SetTooltip(tip)
	systray.SetIcon(iconSet[initial])

	if !c.FirstRunDone {
		notify(appTitle, "Я в трее. Левый клик — включить/выключить. Адрес в игре: "+hostName)
		_ = updateConfig(func(x *Config) { x.FirstRunDone = true })
	}

	// Листенер живёт всё время: при выключенном туннеле отвечает заглушкой.
	if err := proxy.Ensure(); err != nil {
		log.Printf("proxy: %v", err)
		app.set(Failed, "Порт 25565 занят")
	} else if c.AutoConnect {
		app.toggle()
	}
	systray.SetOnTapped(app.toggle)
	go trayLoop()
}

func onExit() {
	log.Printf("выход")
	app.shutdown()
}

func trayLoop() {
	for {
		select {
		case <-mToggle.ClickedCh:
			app.toggle()

		case <-mAutoConn.ClickedCh:
			on := !mAutoConn.Checked()
			setCheck(mAutoConn, on)
			_ = updateConfig(func(c *Config) { c.AutoConnect = on })

		case <-mAutoStart.ClickedCh:
			on := !mAutoStart.Checked()
			if err := setAutostart(on); err != nil {
				log.Printf("autostart: %v", err)
				notify(appTitle, "Не удалось изменить автозапуск")
				break
			}
			setCheck(mAutoStart, on)

		case <-mFolder.ClickedCh:
			openPath(configDir())

		case <-mQuit.ClickedCh:
			systray.Quit()
			return
		}
	}
}

func setCheck(m *systray.MenuItem, on bool) {
	if on {
		m.Check()
	} else {
		m.Uncheck()
	}
}

func startupState(auto bool) State {
	if auto {
		return Connecting
	}
	return Idle
}

func trayText(st State, msg string) (title, tip string) {
	switch st {
	case Connecting:
		if msg == "" {
			msg = "подключаюсь…"
		}
		return "Отмена", appTitle + ": " + msg
	case Connected:
		return "Отключить", appTitle + ": подключено. Клик — отключить"
	case Failed:
		return "Повторить", appTitle + ": " + msg + ". Клик — повторить"
	default:
		return "Подключить", appTitle + ": отключено. Клик — подключить"
	}
}

// Serialize rendering and ignore a delayed update from a previous state.
func (a *App) trayUpdate(st State, msg string) {
	trayMu.Lock()
	defer trayMu.Unlock()
	if !trayReady {
		return
	}
	a.mu.Lock()
	current, closing := a.st, a.closing
	a.mu.Unlock()
	if current != st || closing {
		return
	}
	title, tip := trayText(st, msg)
	if displayed != st {
		systray.UpdateTitle(mToggle, title)
		displayed = st
	}
	systray.SetTooltip(tip)
	systray.SetIcon(iconSet[st])
}
