package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFreshConfigAndExistingConfigPreservation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	created, err := ensureDefaultConfig(path)
	if err != nil || !created {
		t.Fatalf("fresh config: %t %v", created, err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("permissions: %v %v", st, err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.SetupPending || cfg.Mode != "service" || !cfg.Web.Enabled || !cfg.Web.LanEnabled || cfg.Web.Port != 19080 {
		t.Fatalf("bad defaults: %+v", cfg)
	}
	if cfg.ForwardMode != "automatic" || cfg.AutoLocalIP != "127.0.0.1" {
		t.Fatalf("fresh forwarding defaults: %+v", cfg)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	created, err = ensureDefaultConfig(path)
	if err != nil || created {
		t.Fatalf("existing config replaced: %t %v", created, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatal("existing config changed")
	}
}

func TestExistingConfigurationKeepsManualExposure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	old := []byte(`{"mode":"service","setup_key":"test-key","web":{"enabled":true,"port":19080},"tcp_forwards":[{"name":"web","netbird_port":8888,"local_address":"127.0.0.1:8888"}]}`)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	if created, err := ensureDefaultConfig(path); err != nil || created {
		t.Fatalf("migration replaced old config: %v", err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ForwardMode != "manual" || cfg.Web.LanEnabled || len(cfg.TCPForwards) != 1 {
		t.Fatalf("old exposure widened: %+v", cfg)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != string(old) {
		t.Fatal("old config rewritten")
	}
}
