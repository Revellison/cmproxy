//go:build darwin

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestMacPrivateSocketValidation(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", bindSocketPrefix)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(dir)
	path := filepath.Join(dir, bindSocketName)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	uid := uint32(os.Geteuid())
	if err := checkBindSocket(path, uid); err != nil {
		t.Fatal(err)
	}
	if err := checkBindSocket(path, uid+1); err == nil {
		t.Fatal("accepted incorrect socket owner")
	}
	if err := checkBindSocket(filepath.Join(dir, "wrong-socket"), uid); err == nil {
		t.Fatal("accepted unrelated socket path")
	}
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	if err := checkBindSocket(path, uid); err == nil {
		t.Fatal("accepted public socket")
	}
}

func TestMacPrivilegedWebBind(t *testing.T) {
	// Test subprocess replaces the GUI executable's early --bind-web CLI
	// dispatch. It invokes EXACTLY the production helper, not a mock.
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) && os.Args[i+1] == "--bind-web" {
			if err := sendWebPorts(os.Args[i+2:]); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	if os.Getenv("CMPROXY_TEST_MAC_PRIVILEGED") != "1" {
		t.Skip("enable only on a macOS runner with sudo -n and free ports 80/443")
	}
	if os.Geteuid() == 0 {
		t.Fatal("privilege test must start in an unprivileged process")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	elevateTest := func(args ...string) error {
		argv := append([]string{"-n", exe, "-test.run=^TestMacPrivilegedWebBind$", "--"}, args...)
		out, err := exec.Command("sudo", argv...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("privileged test helper: %w: %s", err, out)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	listeners, err := requestPrivilegedWebPorts(ctx, elevateTest)
	if err != nil {
		t.Fatal(err)
	}
	defer closeWebListeners(listeners)
	if len(listeners) != 2 {
		t.Fatalf("got %d sockets", len(listeners))
	}
	for i, port := range []string{"80", "443"} {
		ln := listeners[i].Listener.(*net.TCPListener)
		addr := net.JoinHostPort("127.0.0.1", port)
		if ln.Addr().String() != addr {
			t.Fatalf("wrong listener: %s", ln.Addr())
		}
		if err := ln.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		c, err := net.DialTimeout("tcp4", addr, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		accepted, err := ln.Accept()
		if err != nil {
			c.Close()
			t.Fatal(err)
		}
		accepted.SetDeadline(time.Now().Add(5 * time.Second))
		c.SetDeadline(time.Now().Add(5 * time.Second))
		_, err = io.WriteString(c, "fd")
		if err != nil {
			c.Close()
			accepted.Close()
			t.Fatal(err)
		}
		var payload [2]byte
		_, err = io.ReadFull(accepted, payload[:])
		c.Close()
		accepted.Close()
		if err != nil || string(payload[:]) != "fd" {
			t.Fatalf("unprivileged accept after helper exit failed: %q, %v", payload, err)
		}
		t.Logf("privileged helper exited; unprivileged process accepted %s", addr)
	}
}

func TestMacListenerFDValidation(t *testing.T) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	unix.CloseOnExec(fd)
	err = unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}})
	if err != nil {
		t.Fatal(err)
	}
	sa, err := unix.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(sa.(*unix.SockaddrInet4).Port)
	if err := validateMacListenerFD(fd, port); err == nil {
		t.Fatal("accepted bound but non-listening stream socket")
	}
	if err := unix.Listen(fd, 16); err != nil {
		t.Fatal(err)
	}
	if err := validateMacListenerFD(fd, port); err != nil {
		t.Fatalf("rejected real listener: %v", err)
	}
	if err := validateMacListenerFD(fd, "1"); err == nil {
		t.Fatal("accepted wrong port")
	}
}
