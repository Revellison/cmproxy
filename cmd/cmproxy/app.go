package main

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

type State int

const (
	Idle State = iota
	Connecting
	Connected
	Failed
)

// userErr — ошибка с понятным игроку текстом; подробности уходят только в лог.
type userErr struct {
	msg string
	err error
}

func (e *userErr) Error() string { return e.msg + ": " + e.err.Error() }
func (e *userErr) Unwrap() error { return e.err }
func uerr(msg string, err error) error {
	return &userErr{msg: msg, err: err}
}

type App struct {
	mu      sync.Mutex
	st      State
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	closing bool
}

var app = &App{}

// toggle — левый клик по иконке / пункт меню.
// Idle/Failed → подключаемся; Connecting/Connected → отмена/отключение.
func (a *App) toggle() {
	a.mu.Lock()
	if a.closing {
		a.mu.Unlock()
		return
	}
	switch a.st {
	case Idle, Failed:
		ctx, cancel := context.WithCancel(context.Background())
		a.cancel = cancel
		a.st = Connecting
		a.wg.Add(1)
		a.mu.Unlock()
		a.trayUpdate(Connecting, "Подключаюсь…")
		go a.run(ctx, cancel)
	default:
		cancel := a.cancel
		a.mu.Unlock()
		if cancel != nil {
			cancel() // повторные клики безвредны
		}
	}
}

func (a *App) set(st State, msg string) {
	a.mu.Lock()

	a.st = st
	a.mu.Unlock()

	a.trayUpdate(st, msg)
	if st == Failed {
		notify(appTitle, msg)
	}
}

func (a *App) run(ctx context.Context, cancel context.CancelFunc) {
	defer a.wg.Done()
	defer cancel()

	err := a.session(ctx)
	if ctx.Err() != nil || err == nil {
		a.set(Idle, "")
		return
	}
	msg := "Ошибка подключения"
	var ue *userErr
	if errors.As(err, &ue) {
		msg = ue.msg
	}
	log.Printf("сессия завершилась ошибкой: %v", err)
	a.set(Failed, msg)
}

// session — весь жизненный цикл подключения. Возвращает nil только при штатной отмене.
func (a *App) session(ctx context.Context) error {
	// Быстрый отказ, если порт занят чужой программой.
	if err := proxy.Ensure(); err != nil {
		return uerr("Порт 25565 занят", err)
	}

	hooks := routingHooks{hostsState: hostsState, changeHosts: changeHosts, stopWeb: proxy.StopWeb}
	if err := resetRouting(ctx, hooks); err != nil {
		return uerr("Не удалось восстановить hosts", err)
	}
	a.set(Connecting, "Регистрация в WARP…")
	c, err := ensureWarp(ctx)
	if err != nil {
		return uerr("WARP недоступен", err)
	}

	a.set(Connecting, "Соединение с WARP…")
	t, err := startTunnel(ctx, c)
	if err != nil {
		return uerr("Нет связи с WARP", err)
	}
	defer t.Close()

	a.set(Connecting, "Проверка сервера…")
	dctx, dcancel := context.WithTimeout(ctx, 8*time.Second)
	probe, err := t.net.DialContext(dctx, "tcp", backendAddr)
	dcancel()
	if err != nil {
		return uerr("Сервер не отвечает", err)
	}
	probe.Close()

	proxy.SetTunnel(t.net)
	defer proxy.SetTunnel(nil)

	a.set(Connecting, "Настройка веб-маршрутов и hosts…")
	hooks.startWeb = func(ctx context.Context) (*webProxy, error) {
		return proxy.startWeb(ctx, t.net, bindPlatformWebPorts)
	}
	web, cleanup, err := prepareRouting(ctx, hooks)
	if err != nil {
		// run() normally suppresses errors on cancellation, but a failed
		// hosts rollback must never be silently reported as a normal stop.
		if ctx.Err() != nil {
			if present, stateErr := hostsState(); present || stateErr != nil {
				log.Printf("cancelled route setup: %v; hosts check: %v", err, stateErr)
				notify(appTitle, "Не удалось подтвердить восстановление hosts")
			}
		}
		return uerr("Не удалось настроить маршруты 80/443 и hosts", err)
	}
	defer func() {
		if err := cleanup(); err != nil {
			log.Printf("hosts-remove: %v", err)
			notify(appTitle, "Не удалось убрать запись из hosts")
		}
	}()

	a.set(Connected, "")

	dead := make(chan struct{})
	go watchdog(ctx, t.dev, dead)

	select {
	case <-ctx.Done():
		return nil
	case <-dead:
		return uerr("Связь с WARP потеряна", errors.New("watchdog"))
	case err := <-web.failed:
		return uerr("Локальный веб-прокси недоступен", err)
	}
}

func (a *App) shutdown() {
	a.mu.Lock()
	a.closing = true
	cancel := a.cancel
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	// Wait for hosts cleanup even if the permission dialog is still open.
	a.wg.Wait()
	proxy.Stop()
}
