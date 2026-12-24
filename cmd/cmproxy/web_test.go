package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type testDialFunc func(context.Context, string, string) (net.Conn, error)

func (f testDialFunc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}

type fakeWarp struct {
	testDialFunc
	lookup func(context.Context, string) ([]string, error)
}

func (w fakeWarp) LookupContextHost(ctx context.Context, host string) ([]string, error) {
	return w.lookup(ctx, host)
}

func TestResolveWebAddressesViaWarpIPv4(t *testing.T) {
	public := netip.MustParseAddr("203.0.113.8")
	got, err := resolveWebAddresses(context.Background(), func(_ context.Context, host string) ([]string, error) {
		if host != hostName {
			t.Fatalf("unexpected resolution: %q", host)
		}
		return []string{"junk", "127.0.0.1", "::1", "::ffff:127.0.0.1", "192.168.10.1",
			"169.254.10.1", "100.64.0.2", public.String(), "2001:db8::8", public.String()}, nil
	})
	if err != nil || !reflect.DeepEqual(got, []netip.Addr{public}) {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, addr := range []string{"127.0.0.1", "2001:db8::8"} {
		_, err = resolveWebAddresses(context.Background(), func(context.Context, string) ([]string, error) {
			return []string{addr}, nil
		})
		if err == nil {
			t.Fatal("unusable answer must fail closed:", addr)
		}
	}
}

func TestWebStartupFailsClosedWithoutWarpOrTunnelDNS(t *testing.T) {
	dnsErr := errors.New("tunnel DNS unavailable")
	for _, warp := range []warpNetwork{nil, fakeWarp{lookup: func(context.Context, string) ([]string, error) {
		return nil, dnsErr
	}}} {
		p := &Proxy{}
		_, err := p.startWeb(context.Background(), warp, func(context.Context) ([]webListener, error) {
			t.Fatal("listener opened without a usable tunnel")
			return nil, nil
		})
		if err == nil || (warp != nil && !errors.Is(err, dnsErr)) {
			t.Fatalf("must fail without direct DNS fallback: %v", err)
		}
	}
}

func TestSeparateWebPortsAndTLS(t *testing.T) {
	// Two local test backends; the real host is never contacted.
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != hostName || r.URL.Path != "/start" {
			t.Errorf("HTTP host/path altered: %s %s", r.Host, r.URL.Path)
		}
		http.Redirect(w, r, "https://"+hostName+"/next", http.StatusMovedPermanently)
	}))
	defer httpServer.Close()

	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "example.com" || r.TLS == nil || r.TLS.ServerName != "example.com" {
			t.Errorf("TLS SNI or HTTP Host not preserved: host=%q tls=%v", r.Host, r.TLS)
		}
		io.WriteString(w, "TLS works")
	}))
	defer tlsServer.Close()

	// Exercise the same entry point as App.session. Only the fake WARP
	// network knows the website address and how to reach these two origins.
	p := &Proxy{}
	lookups := 0
	warp := fakeWarp{
		lookup: func(_ context.Context, name string) ([]string, error) {
			lookups++
			if name != hostName {
				t.Fatalf("not the configured website: %q", name)
			}
			return []string{"203.0.113.8"}, nil
		},
		testDialFunc: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var dst string
			switch addr {
			case "203.0.113.8:80":
				dst = httpServer.Listener.Addr().String()
			case "203.0.113.8:443":
				dst = tlsServer.Listener.Addr().String()
			default:
				return nil, errors.New("unexpected WARP destination: " + addr)
			}
			return (&net.Dialer{}).DialContext(ctx, network, dst)
		},
	}
	web, err := p.startWeb(context.Background(), warp, func(context.Context) ([]webListener, error) {
		return reserveWebPorts(func(network, addr string) (net.Listener, error) {
			if network != "tcp4" || (addr != "127.0.0.1:80" && addr != "127.0.0.1:443") {
				return nil, errors.New("unexpected local bind: " + network + " " + addr)
			}
			return net.Listen(network, "127.0.0.1:0")
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.StopWeb()
	if lookups != 1 {
		t.Fatalf("got %d WARP DNS lookups, want 1", lookups)
	}

	// URL remains the public hostname. Only the socket dial is redirected
	// to one of the local test listeners, just as a hosts entry would do.
	local := map[string]string{}
	for _, ln := range web.listeners {
		local[ln.port] = ln.Addr().String()
	}
	dialLocal := func(ctx context.Context, network, addr string) (net.Conn, error) {
		_, port, err := net.SplitHostPort(addr)
		if err != nil || local[port] == "" {
			return nil, errors.New("unexpected client address: " + addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, local[port])
	}
	// httptest's standard certificate is valid for example.com; keep
	// actual certificate verification enabled.
	cfg := tlsServer.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	cfg.InsecureSkipVerify = false
	tr := &http.Transport{DialContext: dialLocal, TLSClientConfig: cfg}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport:     tr,
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Get("http://" + hostName + "/start")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusMovedPermanently || res.Header.Get("Location") != "https://"+hostName+"/next" {
		t.Fatalf("unexpected redirect: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	res, err = client.Get("https://example.com/")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || string(body) != "TLS works" {
		t.Fatalf("TLS response: %q %v", body, err)
	}
}

func TestWebDialFailureStaysOnWarp(t *testing.T) {
	failed := errors.New("WARP unavailable")
	ips := []netip.Addr{netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("203.0.113.2")}
	for _, port := range []string{"80", "443"} {
		var tried []string
		w := &webProxy{ips: ips, dialer: testDialFunc(func(_ context.Context, network, addr string) (net.Conn, error) {
			tried = append(tried, network+" "+addr)
			return nil, failed
		})}
		conn, err := w.dialFixed(context.Background(), port)
		if conn != nil || !errors.Is(err, failed) || !reflect.DeepEqual(tried,
			[]string{"tcp 203.0.113.1:" + port, "tcp 203.0.113.2:" + port}) {
			t.Fatalf("port %s: conn=%v err=%v tried=%v", port, conn, err, tried)
		}
	}
}

func TestWebBindFailureRollsBackAllListeners(t *testing.T) {
	var first net.Listener
	_, err := newWebProxy([]netip.Addr{netip.MustParseAddr("203.0.113.8")}, func(network, addr string) (net.Listener, error) {
		if strings.HasSuffix(addr, ":443") {
			return nil, errors.New("busy")
		}
		var err error
		first, err = net.Listen(network, "127.0.0.1:0")
		return first, err
	}, &net.Dialer{})
	if err == nil || first == nil {
		t.Fatalf("expected second bind failure, got %v", err)
	}
	c, dialErr := net.DialTimeout("tcp", first.Addr().String(), time.Second)
	if c != nil {
		c.Close()
	}
	if dialErr == nil {
		t.Fatal("partial startup leaked the first listener")
	}
}

func TestRoutingPreparationAndCleanup(t *testing.T) {
	for _, tc := range []struct {
		name        string
		stale       bool
		bindErr     bool
		addErr      bool
		removeErr   bool
		cancelOnAdd bool
		want        []string
	}{
		{name: "normal", want: []string{"stop", "start", "add", "remove", "stop"}},
		{name: "stale", stale: true, want: []string{"remove", "stop", "start", "add", "remove", "stop"}},
		{name: "bind fails", bindErr: true, want: []string{"stop", "start"}},
		{name: "partially edited hosts", addErr: true, want: []string{"stop", "start", "add", "remove", "stop"}},
		{name: "cancelled after add", cancelOnAdd: true, want: []string{"stop", "start", "add", "remove", "stop"}},
		{name: "failed remove still retires web", removeErr: true, want: []string{"stop", "start", "add", "remove", "stop"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			present := tc.stale
			var got []string
			var webCtx context.Context
			hooks := routingHooks{
				hostsState: func() (bool, error) { return present, nil },
				changeHosts: func(add bool) error {
					if add {
						got = append(got, "add")
						present = true
						if tc.cancelOnAdd {
							cancel()
						}
						if tc.addErr {
							return errors.New("partially edited")
						}
					} else {
						got = append(got, "remove")
						if tc.removeErr {
							return errors.New("permission denied")
						}
						present = false
					}
					return nil
				},
				startWeb: func(ctx context.Context) (*webProxy, error) {
					webCtx = ctx
					got = append(got, "start")
					if tc.bindErr {
						return nil, errors.New("busy")
					}
					if present {
						t.Fatal("resolve/bind performed while hosts was still mapped")
					}
					return &webProxy{}, nil
				},
				stopWeb: func() { got = append(got, "stop") },
			}
			if err := resetRouting(ctx, hooks); err != nil {
				t.Fatal(err)
			}
			_, cleanup, err := prepareRouting(ctx, hooks)
			if tc.bindErr || tc.addErr || tc.cancelOnAdd {
				if err == nil || cleanup != nil {
					t.Fatalf("expected setup failure, got %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				err = cleanup()
				if (err != nil) != tc.removeErr {
					t.Fatalf("cleanup error: %v", err)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("steps %v, want %v", got, tc.want)
			}
			if webCtx != nil && webCtx.Err() == nil {
				t.Fatal("session retained a usable web context after shutdown")
			}
			if present != tc.removeErr {
				t.Fatalf("unexpected hosts state %v", present)
			}
		})
	}
}

func TestMinecraftUsesOnlyTunnelAndKeepsHalfClose(t *testing.T) {
	// The game's tunnel dial is faked, but the client, proxy, and backend
	// sockets are real TCP connections on loopback.
	backend, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	backendDone := make(chan error, 1)
	go func() {
		c, err := backend.Accept()
		if err != nil {
			backendDone <- err
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		request, err := io.ReadAll(c)
		if err == nil && string(request) != "minecraft" {
			err = errors.New("unexpected game request")
		}
		if err == nil {
			_, err = io.WriteString(c, "game response")
		}
		backendDone <- err
	}()

	p := &Proxy{}
	p.SetTunnel(testDialFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != backendAddr {
			return nil, errors.New("incorrect WARP target: " + addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, backend.Addr().String())
	}))
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			p.handle(c)
		}
	}()
	client, err := net.DialTCP("tcp4", nil, ln.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(client, "minecraft"); err != nil {
		t.Fatal(err)
	}
	if err := client.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	response, err := io.ReadAll(client)
	if err != nil || string(response) != "game response" {
		t.Fatalf("half-close lost response: %q %v", response, err)
	}
	if err := <-backendDone; err != nil {
		t.Fatal(err)
	}
}

func TestWebCloseInterruptsStalledHalfClosedConnection(t *testing.T) {
	backend, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := backend.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	w, err := newWebProxy([]netip.Addr{netip.MustParseAddr("203.0.113.8")}, func(network, _ string) (net.Listener, error) {
		return net.Listen(network, "127.0.0.1:0")
	}, testDialFunc(func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, backend.Addr().String())
	}))
	if err != nil {
		t.Fatal(err)
	}
	client, err := net.DialTCP("tcp4", nil, w.listeners[0].Addr().(*net.TCPAddr))
	if err != nil {
		w.Close()
		t.Fatal(err)
	}
	defer client.Close()
	client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(client, "request"); err != nil {
		w.Close()
		t.Fatal(err)
	}
	if err := client.CloseWrite(); err != nil {
		w.Close()
		t.Fatal(err)
	}
	var remote net.Conn
	select {
	case remote = <-accepted:
	case <-time.After(5 * time.Second):
		w.Close()
		t.Fatal("proxy did not dial test backend")
	}
	defer remote.Close()
	remote.SetDeadline(time.Now().Add(5 * time.Second))
	request, err := io.ReadAll(remote)
	if err != nil || string(request) != "request" {
		remote.Close()
		w.Close()
		t.Fatalf("half-close request: %q, %v", request, err)
	}

	// Backend deliberately keeps its write side open. Closing the web
	// listeners must cancel BOTH connected sockets and return promptly.
	stopped := make(chan struct{})
	go func() {
		w.Close()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		remote.Close()
		<-stopped
		t.Fatal("web shutdown waited for stalled upstream")
	}
}

// Optional runner smoke tests the actual production listener ports without
// changing hosts, starting WARP or dialing any external origin. A denied or
// occupied port is reported explicitly, not mistaken for verified support.
func TestLocalWebPorts(t *testing.T) {
	if os.Getenv("CMPROXY_TEST_LOW_PORTS") != "1" {
		t.Skip("explicit low-port smoke only")
	}
	w, err := newWebProxy([]netip.Addr{netip.MustParseAddr("203.0.113.8")}, net.Listen,
		testDialFunc(func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("external dial forbidden in bind smoke")
		}))
	if err != nil {
		if os.Getenv("CMPROXY_REQUIRE_LOW_PORTS") == "1" {
			t.Fatalf("real TCP ports 80/443 unavailable: %v", err)
		}
		t.Skipf("real TCP ports 80/443 unavailable: %v", err)
	}
	defer w.Close()
	for _, ln := range w.listeners {
		t.Logf("bound actual loopback listener %s", ln.Addr())
	}
}
