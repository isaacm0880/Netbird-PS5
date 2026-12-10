package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func TestIdentityResetBacksUpPeerAndState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if _, err := ensureDefaultConfig(path); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetupPending = false
	if err := writeConfigWithoutLogging(path, cfg); err != nil {
		t.Fatal(err)
	}
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	peerData, err := json.Marshal(map[string]string{"PrivateKey": key.String()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "peer.json"), peerData, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"example":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	next, suffix, err := resetRegisteredIdentity(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !next.SetupPending || next.SetupKey != "" || suffix == "" {
		t.Fatal("reset did not enter setup mode")
	}
	for _, name := range []string{"peer.json", "state.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("live %s remained: %v", name, err)
		}
		backup := filepath.Join(dir, name+".reset-"+suffix)
		st, err := os.Stat(backup)
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatalf("backup %s: %v", name, err)
		}
	}
	saved, _, _, err := loadConfig(path)
	if err != nil || !saved.SetupPending {
		t.Fatalf("reset config: %v", err)
	}
}

func TestIdentityResetRequiresLocalDashboard(t *testing.T) {
	cfg := config{Web: webConfig{LanEnabled: false}}
	if _, _, err := resetRegisteredIdentity(t.TempDir(), cfg); err == nil {
		t.Fatal("identity reset could strand dashboard")
	}
}

func TestIdentityResetRestoresPeerWhenConfigWriteFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if _, err := ensureDefaultConfig(path); err != nil {
		t.Fatal(err)
	}
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	peerData, _ := json.Marshal(map[string]string{"PrivateKey": key.String()})
	peer := filepath.Join(dir, "peer.json")
	if err := os.WriteFile(peer, peerData, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	cfg := config{Web: webConfig{LanEnabled: true}}
	if _, _, err := resetRegisteredIdentity(dir, cfg); err == nil {
		t.Fatal("unsafe config accepted")
	}
	if _, err := existingPrivateKey(peer); err != nil {
		t.Fatalf("peer identity was not restored: %v", err)
	}
}
