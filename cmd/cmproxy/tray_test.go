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
