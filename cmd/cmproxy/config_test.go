package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigMigration(t *testing.T) {
	for _, tc := range []struct {
		name   string
		legacy bool
	}{
		{name: "existing"},
		{name: "import", legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("HOME", base)
			t.Setenv("XDG_CONFIG_HOME", base)
			t.Setenv("APPDATA", base)
			before := getConfig()
			t.Cleanup(func() {
				cfgMu.Lock()
				cfg = before
				cfgMu.Unlock()
			})
			want := Config{
				PrivKey:      "private-key-fixture",
				PeerPub:      "public-key-fixture",
				EndpointIP:   "192.0.2.1",
				AddrV4:       "10.1.0.1",
				LastEndpoint: "192.0.2.1:2408",
				AutoConnect:  true,
				FirstRunDone: true,
			}
			old, err := json.Marshal(struct {
				Config
				AccountID string `json:"account_id"`
				Token     string `json:"token"`
			}{Config: want, AccountID: "legacy-test-account", Token: "legacy-test-token"})
			if err != nil {
				t.Fatal(err)
			}
			path := configPath()
			if tc.legacy {
				cfgBase, err := os.UserConfigDir()
				if err != nil {
					t.Fatal(err)
				}
				path = filepath.Join(cfgBase, "cmcraft", "config.json")
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, old, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := loadConfig(); err != nil {
				t.Fatal(err)
			}
			if got := getConfig(); got != want || !got.hasWarp() {
				t.Fatalf("migrated settings: %+v, want %+v", got, want)
			}
			data, err := os.ReadFile(configPath())
			if err != nil {
				t.Fatal(err)
			}
			var keys map[string]json.RawMessage
			if err := json.Unmarshal(data, &keys); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"account_id", "token"} {
				if _, present := keys[key]; present {
					t.Fatalf("obsolete key %q persisted", key)
				}
			}
			if tc.legacy {
				// Preserve the older app's profile when importing settings.
				source, err := os.ReadFile(path)
				if err != nil || string(source) != string(old) {
					t.Fatal("legacy profile changed")
				}
			}
		})
	}
}
