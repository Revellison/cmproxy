package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

type Config struct {
	// WARP
	PrivKey      string `json:"priv_key"` // base64
	PeerPub      string `json:"peer_pub"` // base64
	EndpointIP   string `json:"endpoint_ip"`
	AddrV4       string `json:"addr_v4"`
	LastEndpoint string `json:"last_endpoint"`

	// Настройки
	AutoConnect  bool `json:"auto_connect"`
	FirstRunDone bool `json:"first_run_done"`
}

func (c Config) hasWarp() bool {
	return c.PrivKey != "" && c.PeerPub != "" && c.AddrV4 != "" && c.EndpointIP != ""
}

var (
	cfgMu sync.Mutex
	cfg   Config
)

func configDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = os.TempDir()
	}
	d := filepath.Join(base, appName)
	_ = os.MkdirAll(d, 0o700)
	return d
}

func configPath() string { return filepath.Join(configDir(), "config.json") }

func loadConfig() error {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	var imported bool
	b, err := os.ReadFile(configPath())
	if errors.Is(err, os.ErrNotExist) {
		// Import the previous profile only when no cmproxy profile exists.
		base, e := os.UserConfigDir()
		if e != nil {
			return e
		}
		b, err = os.ReadFile(filepath.Join(base, "cmcraft", "config.json"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		imported = true
	}
	if err != nil {
		return err
	}

	// Credentials for the one-time WARP enable request are not needed
	// afterwards. Recognize old JSON keys to remove them from our profile
	// without registering a new device or changing the WireGuard settings.
	var stored struct {
		Config
		AccountID json.RawMessage `json:"account_id"`
		Token     json.RawMessage `json:"token"`
	}
	if err := json.Unmarshal(b, &stored); err != nil {
		return err
	}
	cfg = stored.Config
	if imported || stored.AccountID != nil || stored.Token != nil {
		return saveConfigLocked()
	}
	return nil
}

func getConfig() Config {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	return cfg
}

// updateConfig меняет конфиг и сразу сохраняет его на диск (атомарно, права 0600).
func updateConfig(fn func(*Config)) error {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	fn(&cfg)
	return saveConfigLocked()
}
func saveConfigLocked() error {
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	p := configPath()
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
