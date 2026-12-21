package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// Tunnel — userspace WireGuard. Никаких TUN-интерфейсов и системных маршрутов:
// весь стек живёт внутри процесса.
type Tunnel struct {
	dev      *device.Device
	net      *netstack.Net
	endpoint string
}

func (t *Tunnel) Close() { t.dev.Close() }

func wgLogger() *device.Logger {
	return &device.Logger{
		Verbosef: func(string, ...any) {},
		Errorf:   func(f string, a ...any) { log.Printf("wg: "+f, a...) },
	}
}

const batchSize = 6

// startTunnel пробует endpoint'ы пачками: в каждой пачке параллельно поднимается
// по отдельному userspace-устройству, побеждает первое, получившее handshake.
func startTunnel(ctx context.Context, c Config) (*Tunnel, error) {
	cands := endpointCandidates(ctx, c)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	log.Printf("tunnel: кандидатов %d", len(cands))

	deadline := time.Now().Add(35 * time.Second)
	for i := 0; i < len(cands) && time.Now().Before(deadline); i += batchSize {
		batch := cands[i:min(i+batchSize, len(cands))]
		log.Printf("tunnel: пробую %v", batch)
		t, err := raceBatch(ctx, c, batch, 3*time.Second)
		if err == nil {
			log.Printf("tunnel: handshake ок через %s", t.endpoint)
			_ = updateConfig(func(x *Config) { x.LastEndpoint = t.endpoint })
			return t, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, errors.New("handshake не удался ни на одном endpoint")
}

func raceBatch(ctx context.Context, c Config, eps []string, wait time.Duration) (*Tunnel, error) {
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type result struct {
		t   *Tunnel
		err error
	}
	ch := make(chan result, len(eps))
	for _, ep := range eps {
		go func(ep string) {
			t, err := openTunnel(rctx, c, ep, wait)
			ch <- result{t, err}
		}(ep)
	}

	var winner *Tunnel
	for range eps {
		r := <-ch
		if r.err != nil {
			continue
		}
		if winner == nil {
			winner = r.t
			cancel() // остальные пробы сворачиваются
		} else {
			r.t.Close()
		}
	}
	if winner == nil {
		return nil, errors.New("пачка не прошла")
	}
	return winner, nil
}

func openTunnel(ctx context.Context, c Config, endpoint string, wait time.Duration) (*Tunnel, error) {
	privHex, err := b64ToHex(c.PrivKey)
	if err != nil {
		return nil, err
	}
	pubHex, err := b64ToHex(c.PeerPub)
	if err != nil {
		return nil, err
	}
	addr, err := netip.ParseAddr(c.AddrV4)
	if err != nil {
		return nil, err
	}

	// Только IPv4: у интерфейса один v4-адрес, v6 из ответа WARP не используем.
	tun, tnet, err := netstack.CreateNetTUN(
		[]netip.Addr{addr},
		[]netip.Addr{netip.MustParseAddr("1.1.1.1")},
		1280,
	)
	if err != nil {
		return nil, err
	}
	dev := device.NewDevice(tun, conn.NewDefaultBind(), wgLogger())

	ipc := fmt.Sprintf(
		"private_key=%s\npublic_key=%s\nendpoint=%s\npersistent_keepalive_interval=25\nallowed_ip=0.0.0.0/0\n",
		privHex, pubHex, endpoint)
	// allowed_ip=0.0.0.0/0 — правило ВНУТРИ userspace-стека, системные маршруты не меняются.
	if err := dev.IpcSet(ipc); err != nil {
		dev.Close()
		return nil, err
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		return nil, err
	}

	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		if !lastHandshake(dev).IsZero() {
			return &Tunnel{dev: dev, net: tnet, endpoint: endpoint}, nil
		}
		select {
		case <-ctx.Done():
			dev.Close()
			return nil, ctx.Err()
		case <-timeout.C:
			dev.Close()
			return nil, errors.New("handshake timeout")
		case <-tick.C:
		}
	}
}

// lastHandshake парсит last_handshake_time_* из IPC; нулевое время = handshake не было.
func lastHandshake(dev *device.Device) time.Time {
	s, err := dev.IpcGet()
	if err != nil {
		return time.Time{}
	}
	var sec, nsec int64
	for _, l := range strings.Split(s, "\n") {
		if v, ok := strings.CutPrefix(l, "last_handshake_time_sec="); ok {
			sec, _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		} else if v, ok := strings.CutPrefix(l, "last_handshake_time_nsec="); ok {
			nsec, _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		}
	}
	if sec == 0 && nsec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, nsec)
}

// watchdog: при смене сети/сне handshake перестаёт обновляться.
// Сначала переоткрываем UDP-сокет, если не помогло — сообщаем наверх.
func watchdog(ctx context.Context, dev *device.Device, dead chan<- struct{}) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	var rebound time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		hs := lastHandshake(dev)
		if !hs.IsZero() && time.Since(hs) < 4*time.Minute {
			rebound = time.Time{}
			continue
		}
		if rebound.IsZero() {
			log.Printf("watchdog: handshake устарел, переоткрываю сокет")
			if err := dev.BindUpdate(); err != nil {
				log.Printf("watchdog: BindUpdate: %v", err)
			}
			rebound = time.Now()
			continue
		}
		if time.Since(rebound) > 30*time.Second {
			log.Printf("watchdog: связь потеряна")
			close(dead)
			return
		}
	}
}
