//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// elevate запускает exe с правами root и ждёт завершения.
// macOS — диалог пароля через osascript, Linux — pkexec (polkit).
func elevate(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		cmdline := shQuote(exe)
		for _, arg := range args {
			cmdline += " " + shQuote(arg)
		}
		prompt := appTitle + ": нужно изменить hosts для " + hostName
		if len(args) > 0 && args[0] == "--bind-web" {
			prompt = appTitle + ": нужно открыть локальные веб-порты 80 и 443"
		}
		script := fmt.Sprintf(`do shell script %s with prompt %s with administrator privileges`,
			asQuote(cmdline), asQuote(prompt))
		if out, err := exec.Command("osascript", "-e", script).CombinedOutput(); err != nil {
			return fmt.Errorf("osascript: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if _, err := exec.LookPath("pkexec"); err != nil {
		return fmt.Errorf("pkexec не найден; выполни вручную: sudo %s %s", exe, strings.Join(args, " "))
	}
	if out, err := exec.Command("pkexec", append([]string{exe}, args...)...).CombinedOutput(); err != nil {
		return fmt.Errorf("pkexec: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func asQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func hide(cmd *exec.Cmd)              {}
func platformStartup()                {}
func serviceHosts(bool) (bool, error) { return false, nil }
