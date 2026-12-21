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
	AccountID    string `json:"account_id"`
	Token        string `json:"token"`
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
		if err != nil {
			return err
		}
		if err = json.Unmarshal(b, &cfg); err != nil {
			return err
		}
		return saveConfigLocked()
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, &cfg)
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
