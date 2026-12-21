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

	"golang.zx2c4.com/wireguard/tun/netstack"
)

// Proxy слушает 127.0.0.1:25565 всё время жизни программы.
// Пока туннеля нет — отвечает заглушкой (MOTD «включи cmproxy»),
// когда туннель поднят — прозрачно гонит TCP на backendAddr через WARP.
type Proxy struct {
	mu   sync.Mutex
	ln   net.Listener
	tnet atomic.Pointer[netstack.Net]
}

var proxy = &Proxy{}

// Ensure открывает листенер, если он ещё не открыт. Только IPv4.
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

func (p *Proxy) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		p.ln.Close()
		p.ln = nil
	}
}

func (p *Proxy) SetTunnel(t *netstack.Net) { p.tnet.Store(t) }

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
	pipe(c, t)
}

func pipe(c net.Conn, tnet *netstack.Net) {
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	r, err := tnet.DialContext(ctx, "tcp", backendAddr)
	cancel()
	if err != nil {
		log.Printf("proxy: dial %s: %v", backendAddr, err)
		return
	}
	defer r.Close()

	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(r, c); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, r); done <- struct{}{} }()
	<-done // одна сторона закрылась — закрываем обе (defer)
}
