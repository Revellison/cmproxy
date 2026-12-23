package main

import "testing"

func TestTrayLabels(t *testing.T) {
	for _, tc := range []struct {
		state State
		want  string
	}{
		{startupState(false), "Подключить"},
		{startupState(true), "Отмена"},
		{Connected, "Отключить"},
		{Idle, "Подключить"},
		{Failed, "Повторить"},
	} {
		if title, _ := trayText(tc.state, ""); title != tc.want {
			t.Errorf("%v: %q, want %q", tc.state, title, tc.want)
		}
	}
}

func TestTrayConnectingPhase(t *testing.T) {
	for _, msg := range []string{"Настройка hosts…", "Регистрация в WARP…", "Проверка сервера…"} {
		if title, tip := trayText(Connecting, msg); title != "Отмена" || tip != appTitle+": "+msg {
			t.Errorf("phase %q: title=%q; tooltip=%q", msg, title, tip)
		}
	}
	if _, tip := trayText(Connecting, ""); tip != appTitle+": подключаюсь…" {
		t.Errorf("startup tooltip=%q", tip)
	}
}
