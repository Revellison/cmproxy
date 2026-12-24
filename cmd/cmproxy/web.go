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

// The supplied resolver is the IPv4 WARP netstack's DNS resolver, not the
// host OS resolver. Keep only fixed public A answers for this session.
func resolveWebAddresses(ctx context.Context, lookup func(context.Context, string) ([]string, error)) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := lookup(ctx, hostName)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", hostName, err)
	}
	seen := make(map[netip.Addr]bool)
	out := make([]netip.Addr, 0, len(addrs))
	for _, raw := range addrs {
		a, err := netip.ParseAddr(raw)
		if err != nil {
			continue
		}
		a = a.Unmap()
		// The website must not resolve back to this listener or a private
		// LAN. Reject invalid, local, shared and multicast answers. This
		// is an address safety check, not a proof of Internet reachability.
		if !a.Is4() || !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.Zone() != "" || sharedIPv4.Contains(a) || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s has no usable public IPv4 address", hostName)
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
	return startWebProxy(context.Background(), ips, listeners, dialer), nil
}

// Ownership of the already-bound sockets passes to the unprivileged proxy.
func startWebProxy(parent context.Context, ips []netip.Addr, listeners []webListener, dialer tcpDialer) *webProxy {
	ctx, cancel := context.WithCancel(parent)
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
// selects the upstream. Every attempt uses this session's WARP dialer.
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

// Restore any stale managed mapping before doing slow WARP startup work.
func resetRouting(ctx context.Context, h routingHooks) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	present, err := h.hostsState()
	if err != nil {
		return err
	}
	if present {
		if err := h.changeHosts(false); err != nil {
			return fmt.Errorf("remove stale hosts entry: %w", err)
		}
	}
	h.stopWeb()
	return ctx.Err()
}

// Install hosts only after WARP and both local web listeners are ready.
// Retire all web connections on session cancellation; even a failed hosts
// cleanup must not keep either a dead WARP stack or a direct fallback alive.
func prepareRouting(ctx context.Context, h routingHooks) (*webProxy, func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	webCtx, cancelWeb := context.WithCancel(ctx)
	web, err := h.startWeb(webCtx)
	if err != nil {
		cancelWeb()
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		cancelWeb()
		h.stopWeb()
		return nil, nil, err
	}
	cleanup := func() error {
		cancelWeb()
		defer h.stopWeb()
		return h.changeHosts(false)
	}
	if err := h.changeHosts(true); err != nil {
		return nil, nil, errors.Join(err, cleanup())
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, errors.Join(err, cleanup())
	}
	return web, cleanup, nil
}
