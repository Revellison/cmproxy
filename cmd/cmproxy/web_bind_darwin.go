//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const bindSocketPrefix = "cmproxy-bind-"
const bindSocketName = "s"

// macOS requires root to bind ports below 1024. Try ordinary permission
// first; only on a permission error request the short-lived FD helper.
// Busy ports and all other failures remain hard errors.
func bindPlatformWebPorts(ctx context.Context) ([]webListener, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	listeners, err := reserveWebPorts(net.Listen)
	if err == nil || !errors.Is(err, os.ErrPermission) {
		return listeners, err
	}
	return requestPrivilegedWebPorts(ctx, elevate)
}

// This runs in the unprivileged GUI. The unique, private directory prevents
// other local users from connecting/replacing the socket. Peer credentials
// additionally require that received rights came from root.
func requestPrivilegedWebPorts(ctx context.Context, elevateBind func(...string) error) ([]webListener, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("/tmp", bindSocketPrefix)
	if err != nil {
		return nil, err
	}
	defer os.Remove(dir)
	path := filepath.Join(dir, bindSocketName)
	server, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	defer server.Close()
	if err := os.Chmod(path, 0600); err != nil {
		return nil, err
	}

	type result struct {
		listeners []webListener
		err       error
	}
	done := make(chan result, 1)
	go func() {
		listeners, err := acceptWebPorts(server)
		done <- result{listeners, err}
	}()

	// Wait for the administrator dialog to finish even if the user
	// cancels the connection. The receiver runs concurrently so root
	// does not need to stay alive after transferring the descriptors.
	elevateErr := elevateBind("--bind-web", path, strconv.Itoa(os.Geteuid()), strconv.Itoa(os.Getpid()))
	if elevateErr != nil || ctx.Err() != nil {
		server.Close()
		r := <-done
		closeWebListeners(r.listeners)
		return nil, errors.Join(elevateErr, ctx.Err())
	}
	select {
	case r := <-done:
		if err := ctx.Err(); err != nil {
			closeWebListeners(r.listeners)
			return nil, err
		}
		return r.listeners, r.err
	case <-ctx.Done():
		server.Close()
		r := <-done
		closeWebListeners(r.listeners)
		return nil, ctx.Err()
	case <-time.After(5 * time.Second):
		server.Close()
		r := <-done
		closeWebListeners(r.listeners)
		return nil, errors.New("web bind helper did not transfer listening sockets")
	}
}

func acceptWebPorts(server *net.UnixListener) ([]webListener, error) {
	conn, err := server.AcceptUnix()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	uid, _, err := unixPeer(conn, false)
	if err != nil {
		return nil, err
	}
	if uid != 0 {
		return nil, errors.New("web bind peer is not privileged")
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return nil, err
	}
	listeners, err := receiveWebPorts(conn)
	if err != nil {
		return nil, err
	}
	// Acknowledge only after the descriptors have been received, validated
	// and duplicated by net.FileListener. Darwin can invalidate SCM_RIGHTS
	// sockets if the sender drops its reference before adoption.
	if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		closeWebListeners(listeners)
		return nil, err
	}
	n, err := conn.Write([]byte{2})
	if err != nil || n != 1 {
		closeWebListeners(listeners)
		return nil, fmt.Errorf("acknowledge web socket adoption: %d bytes, %v", n, err)
	}
	return listeners, nil
}

func unixPeer(conn *net.UnixConn, needPID bool) (uid uint32, pid int, err error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, 0, err
	}
	var optErr error
	err = raw.Control(func(fd uintptr) {
		var cred *unix.Xucred
		cred, optErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if optErr != nil {
			return
		}
		uid = cred.Uid
		if needPID {
			pid, optErr = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
		}
	})
	if err != nil {
		return 0, 0, err
	}
	return uid, pid, optErr
}

// The helper only connects to a socket in the caller's private temporary
// directory, with no symlink or unrelated filesystem access. Peer UID and
// PID are independently checked after connecting to close the path race.
func checkBindSocket(path string, uid uint32) error {
	dir := filepath.Dir(path)
	if path != filepath.Clean(path) || filepath.Base(path) != bindSocketName ||
		filepath.Dir(dir) != "/tmp" || !strings.HasPrefix(filepath.Base(dir), bindSocketPrefix) {
		return errors.New("invalid web bind socket path")
	}
	d, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !d.IsDir() || d.Mode().Perm() != 0700 {
		return errors.New("web bind directory is not private")
	}
	ds, ok := d.Sys().(*syscall.Stat_t)
	if !ok || ds.Uid != uid {
		return errors.New("web bind directory owner mismatch")
	}
	s, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if s.Mode()&os.ModeSocket == 0 || s.Mode().Perm() != 0600 {
		return errors.New("web bind socket is not private")
	}
	ss, ok := s.Sys().(*syscall.Stat_t)
	if !ok || ss.Uid != uid {
		return errors.New("web bind socket owner mismatch")
	}
	return nil
}

// Privileged entry point. This does not read configuration, touch hosts,
// accept TCP clients, start a tunnel, or handle any traffic. It binds exactly
// two loopback sockets, transfers their descriptors to the verified GUI,
// closes its own copies and exits.
func webBindCLI(args []string) int {
	if err := sendWebPorts(args); err != nil {
		fmt.Fprintln(os.Stderr, "web bind:", err)
		return 1
	}
	return 0
}

func sendWebPorts(args []string) error {
	if len(args) != 3 || os.Geteuid() != 0 {
		return errors.New("web bind requires administrator privileges and a private GUI socket")
	}
	uid, err := strconv.ParseUint(args[1], 10, 32)
	if err != nil || uid == 0 {
		return errors.New("invalid GUI uid")
	}
	pid, err := strconv.Atoi(args[2])
	if err != nil || pid <= 1 {
		return errors.New("invalid GUI pid")
	}
	if err := checkBindSocket(args[0], uint32(uid)); err != nil {
		return err
	}
	c, err := net.DialTimeout("unix", args[0], 5*time.Second)
	if err != nil {
		return err
	}
	conn := c.(*net.UnixConn)
	defer conn.Close()
	peerUID, peerPID, err := unixPeer(conn, true)
	if err != nil {
		return err
	}
	if peerUID != uint32(uid) || peerPID != pid {
		return errors.New("web bind peer credentials mismatch")
	}

	listeners, err := reserveWebPorts(net.Listen)
	if err != nil {
		return err
	}
	defer closeWebListeners(listeners)
	var files []*os.File
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	for _, ln := range listeners {
		f, err := ln.Listener.(*net.TCPListener).File()
		if err != nil {
			return err
		}
		files = append(files, f)
	}
	if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	rights := unix.UnixRights(int(files[0].Fd()), int(files[1].Fd()))
	n, oobn, err := conn.WriteMsgUnix([]byte{1}, rights, nil)
	if err != nil {
		return err
	}
	if n != 1 || oobn != len(rights) {
		return errors.New("incomplete web bind descriptor transfer")
	}
	// Hold both original listeners and the transferred file copies until
	// the unprivileged peer has adopted them. On macOS an immediate close
	// after sendmsg can produce EOF on SCM_RIGHTS-received sockets.
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	var ack [1]byte
	if _, err := io.ReadFull(conn, ack[:]); err != nil {
		return fmt.Errorf("waiting for web socket adoption: %w", err)
	}
	if ack[0] != 2 {
		return errors.New("invalid web socket adoption acknowledgement")
	}
	return nil
}

// Only accept two listening TCP sockets at the fixed expected addresses.
// Close all received descriptors even for partial/malformed messages;
// net.FileListener makes its own duplicate before our file is closed.
func receiveWebPorts(conn *net.UnixConn) ([]webListener, error) {
	var data [1]byte
	oob := make([]byte, unix.CmsgSpace(8*4))
	n, oobn, flags, _, readErr := conn.ReadMsgUnix(data[:], oob)
	msgs, parseErr := unix.ParseSocketControlMessage(oob[:oobn])
	var fds []int
	defer func() {
		for _, fd := range fds {
			if fd >= 0 {
				unix.Close(fd)
			}
		}
	}()
	var rightsErr error
	for _, msg := range msgs {
		rights, err := unix.ParseUnixRights(&msg)
		if err != nil {
			rightsErr = err
			continue
		}
		for _, fd := range rights {
			unix.CloseOnExec(fd)
			fds = append(fds, fd)
		}
	}
	if readErr != nil {
		return nil, readErr
	}
	if parseErr != nil {
		return nil, parseErr
	}
	if rightsErr != nil {
		return nil, rightsErr
	}
	if n != 1 || data[0] != 1 || flags&(unix.MSG_CTRUNC|unix.MSG_TRUNC) != 0 || len(fds) != 2 {
		return nil, errors.New("invalid web bind descriptor message")
	}
	var listeners []webListener
	for i, port := range []string{"80", "443"} {
		if err := validateMacListenerFD(fds[i], port); err != nil {
			closeWebListeners(listeners)
			return nil, err
		}
		f := os.NewFile(uintptr(fds[i]), "cmproxy-web-listener")
		ln, err := net.FileListener(f)
		f.Close()
		fds[i] = -1
		if err != nil {
			closeWebListeners(listeners)
			return nil, err
		}
		_, tcp := ln.(*net.TCPListener)
		if !tcp || ln.Addr().String() != net.JoinHostPort("127.0.0.1", port) {
			ln.Close()
			closeWebListeners(listeners)
			return nil, errors.New("received descriptor has incorrect local address")
		}
		listeners = append(listeners, webListener{ln, port})
	}
	return listeners, nil
}

// Darwin defines the SO_ACCEPTCONN flag but does not support querying it
// via getsockopt(SOL_SOCKET). Check the type and exact bound IPv4 address,
// then verify the socket can accept without blocking. No packet is sent
// and no connection is made by this validation.
func validateMacListenerFD(fd int, port string) error {
	kind, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || kind != unix.SOCK_STREAM {
		return fmt.Errorf("received descriptor is not a stream socket: %v", err)
	}
	sa, err := unix.Getsockname(fd)
	if err != nil {
		return fmt.Errorf("inspect bound web socket: %w", err)
	}
	a, ok := sa.(*unix.SockaddrInet4)
	wantPort, err := strconv.Atoi(port)
	if err != nil || !ok || a.Addr != [4]byte{127, 0, 0, 1} || a.Port != wantPort {
		return errors.New("received descriptor has incorrect bound address")
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		return fmt.Errorf("set received web socket nonblocking: %w", err)
	}
	for i := 0; i < 3; i++ {
		client, _, err := unix.Accept(fd)
		switch {
		case err == nil:
			// A connection raced the handoff, before hosts was changed.
			// It also proves this is a listening socket. Do not retain it.
			unix.Close(client)
			return nil
		case errors.Is(err, unix.EAGAIN), errors.Is(err, unix.EWOULDBLOCK):
			return nil
		case errors.Is(err, unix.EINTR), errors.Is(err, unix.ECONNABORTED):
			continue
		default:
			return fmt.Errorf("received web socket is not accepting: %w", err)
		}
	}
	return errors.New("could not validate received web listener")
}
