package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// Неофициальный API Cloudflare WARP (как в wgcf). Версии меняются:
// если регистрация начнёт отваливаться, сверь значения с актуальным wgcf
// и добавь новую пару в начало списка.
const warpAPI = "https://api.cloudflareclient.com"

type apiProfile struct{ version, client string }

var apiProfiles = []apiProfile{
	{"v0a1922", "a-6.3-1922"},
	{"v0a2483", "a-6.81-2410012252.0"},
}

// API Cloudflare принимает только TLS 1.2 — с 1.3 отказывает (так же делает wgcf).
var warpHTTP = &http.Client{
	Timeout: 20 * time.Second,
	Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:   false,
		TLSHandshakeTimeout: 10 * time.Second,
	},
}

type regResp struct {
	ID     string `json:"id"`
	Token  string `json:"token"`
	Config struct {
		Peers []struct {
			PublicKey string `json:"public_key"`
			Endpoint  struct {
				V4   string `json:"v4"`
				Host string `json:"host"`
			} `json:"endpoint"`
		} `json:"peers"`
		Interface struct {
			Addresses struct {
				V4 string `json:"v4"`
			} `json:"addresses"`
		} `json:"interface"`
	} `json:"config"`
}

// ensureWarp возвращает сохранённый конфиг или регистрируется (один раз).
func ensureWarp(ctx context.Context) (Config, error) {
	if c := getConfig(); c.hasWarp() {
		return c, nil
	}
	log.Printf("warp: регистрация нового устройства")
	r, err := registerWarp(ctx)
	if err != nil {
		return Config{}, err
	}
	// Сохраняем сразу, чтобы больше не регистрироваться (rate limit).
	if err := updateConfig(func(c *Config) {
		c.AccountID, c.Token = r.AccountID, r.Token
		c.PrivKey, c.PeerPub = r.PrivKey, r.PeerPub
		c.EndpointIP, c.AddrV4 = r.EndpointIP, r.AddrV4
		c.LastEndpoint = ""
	}); err != nil {
		return Config{}, fmt.Errorf("сохранение конфига: %w", err)
	}
	return getConfig(), nil
}

func registerWarp(ctx context.Context) (Config, error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return Config{}, err
	}
	privB64 := base64.StdEncoding.EncodeToString(priv.Bytes())
	pubB64 := base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes())

	var lastErr error
	for _, prof := range apiProfiles {
		for attempt := 0; attempt < 2; attempt++ {
			c, err := tryRegister(ctx, prof, privB64, pubB64)
			if err == nil {
				return c, nil
			}
			lastErr = err
			log.Printf("warp: %s попытка %d: %v", prof.version, attempt+1, err)
			select {
			case <-ctx.Done():
				return Config{}, ctx.Err()
			case <-time.After(time.Duration(attempt+1) * time.Second):
			}
		}
	}
	return Config{}, lastErr
}

func tryRegister(ctx context.Context, prof apiProfile, privB64, pubB64 string) (Config, error) {
	body := map[string]any{
		"key":        pubB64,
		"install_id": "",
		"fcm_token":  "",
		"tos":        time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"type":       "Android",
		"model":      "PC",
		"locale":     "en_US",
	}
	data, status, err := warpDo(ctx, prof, http.MethodPost, "/reg", "", body)
	if err != nil {
		return Config{}, err
	}
	if status != http.StatusOK {
		return Config{}, fmt.Errorf("reg: HTTP %d: %s", status, trunc(data, 200))
	}
	var r regResp
	if err := json.Unmarshal(data, &r); err != nil {
		return Config{}, fmt.Errorf("reg: разбор ответа: %w", err)
	}
	if len(r.Config.Peers) == 0 || r.Config.Peers[0].PublicKey == "" {
		return Config{}, errors.New("reg: в ответе нет peer")
	}
	peer := r.Config.Peers[0]

	// Нужен именно IP: wireguard-go не резолвит имена в endpoint.
	ip := ""
	if h, _, err := net.SplitHostPort(peer.Endpoint.V4); err == nil {
		ip = h
	}
	if _, err := netip.ParseAddr(ip); err != nil {
		host, _, _ := net.SplitHostPort(peer.Endpoint.Host)
		if host == "" {
			host = "engage.cloudflareclient.com"
		}
		addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		if err != nil || len(addrs) == 0 {
			return Config{}, fmt.Errorf("reg: не удалось получить IP endpoint: %v", err)
		}
		ip = addrs[0].String()
	}

	addr := strings.TrimSpace(r.Config.Interface.Addresses.V4)
	if _, err := netip.ParseAddr(addr); err != nil {
		return Config{}, fmt.Errorf("reg: плохой IPv4 интерфейса %q", addr)
	}

	// Включаем устройство (как делает wgcf). Не критично, ошибки только в лог.
	if r.ID != "" && r.Token != "" {
		if _, st, err := warpDo(ctx, prof, http.MethodPatch, "/reg/"+r.ID, r.Token,
			map[string]any{"warp_enabled": true}); err != nil || st >= 300 {
			log.Printf("warp: enable: status=%d err=%v", st, err)
		}
	}

	return Config{
		AccountID:  r.ID,
		Token:      r.Token,
		PrivKey:    privB64,
		PeerPub:    peer.PublicKey,
		EndpointIP: ip,
		AddrV4:     addr,
	}, nil
}

func warpDo(ctx context.Context, prof apiProfile, method, path, token string, body any) ([]byte, int, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, warpAPI+"/"+prof.version+path, rd)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("User-Agent", "okhttp/3.12.1")
	req.Header.Set("CF-Client-Version", prof.client)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := warpHTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return data, resp.StatusCode, nil
}

func trunc(b []byte, n int) string {
	if len(b) > n {
		b = b[:n]
	}
	return string(b)
}

// wireguard-go в IPC принимает ключи в hex, а API отдаёт base64.
func b64ToHex(s string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 32 {
		return "", errors.New("некорректный ключ WireGuard")
	}
	return hex.EncodeToString(b), nil
}
