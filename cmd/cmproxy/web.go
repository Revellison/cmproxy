package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"sync"
	"time"
)

const maxWebClients = 256

var sharedIPv4 = netip.MustParsePrefix("100.64.0.0/10")

// Resolve the real public website before hosts is modified. Cache only
// numerical endpoints for this session; subsequent reconnects resolve anew.
// In particular, never resolve the overridden name from a web handler.
func resolveWebAddresses(ctx context.Context, lookup func(context.Context, string, string) ([]netip.Addr, error)) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := lookup(ctx, "ip", hostName)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", hostName, err)
	}
	seen := make(map[netip.Addr]bool)
	out := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		a = a.Unmap()
		// The website must not resolve back to this listener or a private
		// LAN. Reject invalid, local, shared and multicast answers. This
		// is an address safety check, not a proof of Internet reachability.
		if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.Zone() != "" || sharedIPv4.Contains(a) || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s has no usable public IP address", hostName)
	}
	return out, nil
}

type webListener struct {
	net.Listener
	port string
}

type webProxy struct {
	ctx       context.Context
	cancel    context.CancelFunc
	dialer    tcpDialer
	ips       []netip.Addr
	listeners []webListener
	failed    chan error

	mu      sync.Mutex
	closed  bool
	clients map[net.Conn]struct{}
	wg      sync.WaitGroup
}

// reserveWebPorts is shared by the GUI, the macOS privileged helper,
// and tests. The privilege boundary grants only these two fixed listeners,
// and no listener survives a partial failure.
func reserveWebPorts(listen func(string, string) (net.Listener, error)) ([]webListener, error) {
	var listeners []webListener
	for _, port := range []string{"80", "443"} {
		addr := net.JoinHostPort("127.0.0.1", port)
		ln, err := listen("tcp4", addr)
		if err != nil {
			closeWebListeners(listeners)
			return nil, fmt.Errorf("listen %s: %w", addr, err)
		}
		listeners = append(listeners, webListener{ln, port})
	}
	return listeners, nil
}

func closeWebListeners(listeners []webListener) {
	for _, ln := range listeners {
		ln.Close()
	}
}

func newWebProxy(ips []netip.Addr, listen func(string, string) (net.Listener, error), dialer tcpDialer) (*webProxy, error) {
	listeners, err := reserveWebPorts(listen)
	if err != nil {
		return nil, err
	}
	return startWebProxy(ips, listeners, dialer), nil
}

// Ownership of the already-bound sockets passes to the unprivileged proxy.
func startWebProxy(ips []netip.Addr, listeners []webListener, dialer tcpDialer) *webProxy {
	ctx, cancel := context.WithCancel(context.Background())
	w := &webProxy{
		ctx:       ctx,
		cancel:    cancel,
		dialer:    dialer,
		ips:       append([]netip.Addr(nil), ips...),
		listeners: listeners,
		failed:    make(chan error, 1),
		clients:   make(map[net.Conn]struct{}),
	}
	for _, ln := range w.listeners {
		w.wg.Add(1)
		go w.accept(ln)
	}
	return w
}

func (w *webProxy) accept(ln webListener) {
	defer w.wg.Done()
	for {
		c, err := ln.Accept()
		if err != nil {
			if w.ctx.Err() == nil {
				select {
				case w.failed <- fmt.Errorf("listen %s: %w", ln.Addr(), err):
				default:
				}
			}
			return
		}
		w.mu.Lock()
		if w.closed || len(w.clients) >= maxWebClients {
			w.mu.Unlock()
			c.Close()
			continue
		}
		w.clients[c] = struct{}{}
		w.wg.Add(1)
		w.mu.Unlock()
		go w.handle(c, ln.port)
	}
}

func (w *webProxy) handle(c net.Conn, port string) {
	defer w.wg.Done()
	defer func() {
		c.Close()
		w.mu.Lock()
		delete(w.clients, c)
		w.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(w.ctx, 10*time.Second)
	upstream, err := w.dialFixed(ctx, port)
	cancel()
	if err != nil {
		if w.ctx.Err() == nil {
			log.Printf("web proxy: dial %s:%s: %v", hostName, port, err)
		}
		return
	}
	defer upstream.Close()
	// Close both ends on shutdown, including a half-closed client whose
	// upstream is stalled waiting to send a response.
	stop := context.AfterFunc(w.ctx, func() {
		c.Close()
		upstream.Close()
	})
	defer stop()
	relay(c, upstream)
}

// The only possible destinations are the cached website addresses and the
// listener's fixed port. No request URI, Host, SNI or client-provided address
// selects the upstream. Traffic is never sent via the Minecraft tunnel.
func (w *webProxy) dialFixed(ctx context.Context, port string) (net.Conn, error) {
	if port != "80" && port != "443" {
		return nil, fmt.Errorf("invalid web port")
	}
	var lastErr error = errors.New("no public website address")
	for _, ip := range w.ips {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
		c, err := w.dialer.DialContext(attempt, "tcp", net.JoinHostPort(ip.String(), port))
		cancel()
		if err == nil {
			return c, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func (w *webProxy) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	w.cancel()
	for _, ln := range w.listeners {
		ln.Close()
	}
	for c := range w.clients {
		c.Close()
	}
	w.mu.Unlock()
	w.wg.Wait()
}

type routingHooks struct {
	hostsState  func() (bool, error)
	changeHosts func(bool) error
	startWeb    func(context.Context) (*webProxy, error)
	stopWeb     func()
}

// prepareRouting owns the transition between normal OS DNS and the local
// proxy. It handles a stale managed hosts entry before DNS resolution, and
// keeps web forwarding alive on a failed cleanup if hosts still points here.
// The caller must defer the returned cleanup before starting WARP.
func prepareRouting(ctx context.Context, h routingHooks) (*webProxy, func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	present, err := h.hostsState()
	if err != nil {
		return nil, nil, err
	}
	if present {
		if err := h.changeHosts(false); err != nil {
			return nil, nil, fmt.Errorf("remove stale hosts entry: %w", err)
		}
	}
	// A previous cleanup could have kept web forwarders alive until we
	// successfully removed the stale entry above.
	h.stopWeb()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	web, err := h.startWeb(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		h.stopWeb()
		return nil, nil, err
	}
	cleanup := func() error {
		if err := h.changeHosts(false); err != nil {
			// A failed privileged operation may still have removed the entry.
			if present, checkErr := h.hostsState(); checkErr == nil && !present {
				h.stopWeb()
			}
			return err
		}
		h.stopWeb()
		return nil
	}
	if err := h.changeHosts(true); err != nil {
		return nil, nil, errors.Join(err, cleanup())
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, errors.Join(err, cleanup())
	}
	return web, cleanup, nil
}
