package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// The virtual addresses and services exist only inside wireguard-go's real
// userspace stack. The only OS listeners are disposable loopback frontend
// ports; no WireGuard endpoint, real DNS resolver or public origin is needed.
func TestThreeRoutesUseNativeNetstack(t *testing.T) {
	webIP := netip.MustParseAddr("192.0.2.47")
	gameIP := netip.MustParseAddr("192.0.2.48")
	tun, warp, err := netstack.CreateNetTUN([]netip.Addr{webIP, gameIP}, []netip.Addr{webIP}, 1280)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	dns, err := warp.ListenUDPAddrPort(netip.AddrPortFrom(webIP, 53))
	if err != nil {
		t.Fatal(err)
	}
	defer dns.Close()
	dnsDone := make(chan error, 1)
	go func() {
		buf := make([]byte, 1500)
		dns.SetDeadline(time.Now().Add(5 * time.Second))
		n, peer, err := dns.ReadFrom(buf)
		var m dnsmessage.Message
		if err == nil {
			err = m.Unpack(buf[:n])
		}
		if err == nil && (len(m.Questions) != 1 || m.Questions[0].Name.String() != hostName+"." || m.Questions[0].Type != dnsmessage.TypeA) {
			err = fmt.Errorf("unexpected tunneled DNS query: %v", m.Questions)
		}
		if err == nil {
			q := m.Questions[0]
			m.Header.Response, m.Header.RecursionAvailable = true, true
			m.Answers = []dnsmessage.Resource{{
				Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, Type: dnsmessage.TypeA, TTL: 60},
				Body:   &dnsmessage.AResource{A: webIP.As4()},
			}}
			var out []byte
			if out, err = m.Pack(); err == nil {
				_, err = dns.WriteTo(out, peer)
			}
		}
		dnsDone <- err
	}()

	p := &Proxy{}
	p.SetTunnel(warp)
	defer p.SetTunnel(nil)
	previous := backendAddr
	backendAddr = netip.AddrPortFrom(gameIP, 25565).String()
	defer func() { backendAddr = previous }()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	w, err := p.startWeb(ctx, warp, func(context.Context) ([]webListener, error) {
		return reserveWebPorts(func(network, _ string) (net.Listener, error) {
			return net.Listen(network, "127.0.0.1:0")
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.StopWeb()
	if err := <-dnsDone; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ip   netip.Addr
		port uint16
	}{{webIP, 80}, {webIP, 443}, {gameIP, 25565}} {
		t.Run(fmt.Sprint(tc.port), func(t *testing.T) {
			up, err := warp.ListenTCPAddrPort(netip.AddrPortFrom(tc.ip, tc.port))
			if err != nil {
				t.Fatal(err)
			}
			defer up.Close()
			serverDone := make(chan error, 1)
			go func() {
				conn, err := up.Accept()
				if err == nil {
					defer conn.Close()
					conn.SetDeadline(time.Now().Add(3 * time.Second))
					var b [1]byte
					if _, err = io.ReadFull(conn, b[:]); err == nil {
						_, err = conn.Write([]byte{b[0] + 1})
					}
				}
				serverDone <- err
			}()
			var front string
			if tc.port == 25565 {
				ln, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer ln.Close()
				front = ln.Addr().String()
				go func() {
					if c, err := ln.Accept(); err == nil {
						p.handle(c)
					}
				}()
			} else {
				for _, ln := range w.listeners {
					if ln.port == fmt.Sprint(tc.port) {
						front = ln.Addr().String()
					}
				}
			}
			c, err := net.DialTimeout("tcp4", front, 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(3 * time.Second))
			if _, err := c.Write([]byte{41}); err != nil {
				t.Fatal(err)
			}
			var b [1]byte
			if _, err := io.ReadFull(c, b[:]); err != nil || b[0] != 42 {
				t.Fatalf("no response from in-stack %s:%d: %v %v", tc.ip, tc.port, b, err)
			}
			if err := <-serverDone; err != nil {
				t.Fatal(err)
			}
		})
	}
}
