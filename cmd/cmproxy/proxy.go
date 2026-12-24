package main

import (
	"cmproxy/internal/minecraft"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

type tcpDialer interface {
	DialContext(context.Context, string, string) (net.Conn, error)
}

// Both operations belong to the same userspace WARP stack. The website
// cannot accidentally use an OS TCP dialer or the system hosts resolver.
type warpNetwork interface {
	tcpDialer
	LookupContextHost(context.Context, string) ([]string, error)
}

type tunnelDialer struct {
	dialer tcpDialer
}

// Proxy keeps the Minecraft listener for the local offline MOTD. Web
// listeners are separate and only live while a hosts mapping is in use.
type Proxy struct {
	mu   sync.Mutex
	ln   net.Listener
	web  *webProxy
	tnet atomic.Pointer[tunnelDialer]
}

var proxy = &Proxy{}

// Ensure opens the game listener if necessary. Only IPv4.
func (p *Proxy) Ensure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		return nil
	}
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", localPort))
	if err != nil {
		return err
	}
	p.ln = ln
	go p.acceptLoop(ln)
	return nil
}

func (p *Proxy) startWeb(ctx context.Context, warp warpNetwork, bind func(context.Context) ([]webListener, error)) (*webProxy, error) {
	if warp == nil {
		return nil, fmt.Errorf("WARP network unavailable")
	}
	ips, err := resolveWebAddresses(ctx, warp.LookupContextHost)
	if err != nil {
		return nil, err
	}
	listeners, err := bind(ctx)
	if err != nil {
		return nil, err
	}
	w := startWebProxy(ctx, ips, listeners, warp)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.web != nil {
		w.Close()
		return nil, fmt.Errorf("web proxy already running")
	}
	p.web = w
	return w, nil
}

func (p *Proxy) StopWeb() {
	p.mu.Lock()
	w := p.web
	p.web = nil
	p.mu.Unlock()
	if w != nil {
		w.Close()
	}
}

func (p *Proxy) Stop() {
	p.StopWeb()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		p.ln.Close()
		p.ln = nil
	}
}

func (p *Proxy) SetTunnel(t tcpDialer) {
	if t == nil {
		p.tnet.Store(nil)
		return
	}
	p.tnet.Store(&tunnelDialer{dialer: t})
}

func (p *Proxy) acceptLoop(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			ln.Close()
			p.mu.Lock()
			if p.ln == ln {
				p.ln = nil
			}
			p.mu.Unlock()
			return
		}
		go p.handle(c)
	}
}

func (p *Proxy) handle(c net.Conn) {
	t := p.tnet.Load()
	if t == nil {
		minecraft.ServeMOTD(c)
		return
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	r, err := t.dialer.DialContext(ctx, "tcp", backendAddr)
	cancel()
	if err != nil {
		log.Printf("proxy: dial %s: %v", backendAddr, err)
		return
	}
	defer r.Close()

	relay(c, r)
}

// relay preserves byte streams, including a TCP half-close followed by a
// response. It never interprets Minecraft, TLS or HTTP bytes. A hard error
// closes both sockets so the other copy goroutine cannot be left blocked.
func relay(c, r net.Conn) {
	done := make(chan error, 2)
	copyTo := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if err == nil {
			if cw, ok := dst.(interface{ CloseWrite() error }); ok {
				err = cw.CloseWrite()
			} else {
				// For non-TCP implementations that cannot half-close, fall
				// back to the original close-on-EOF behaviour.
				err = dst.Close()
				if err == nil {
					err = net.ErrClosed
				}
			}
		}
		done <- err
	}
	go copyTo(r, c)
	go copyTo(c, r)
	if err := <-done; err != nil {
		c.Close()
		r.Close()
	}
	<-done
}
