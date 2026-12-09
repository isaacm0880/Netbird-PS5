package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func TestLoadConfigRejectsExposedSecretAndTrailingData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	body := `{"setup_key":"secret","management_url":"https://management.example:443"}`
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := loadConfig(path); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("permissions: %v", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, startup, diagnostic, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Hostname != "PS5" || startup != 90*time.Second || diagnostic != 60*time.Second {
		t.Fatalf("defaults: %+v %s %s", cfg, startup, diagnostic)
	}
	if err := os.WriteFile(path, []byte(body+` {}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := loadConfig(path); err == nil {
		t.Fatal("multiple values accepted")
	}
}

func TestLineRedactorAcrossWrites(t *testing.T) {
	var out bytes.Buffer
	w := &lineRedactor{dst: &out, secret: "secret-value"}
	if _, err := w.Write([]byte("setup=sec")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("ret-value\n")); err != nil {
		t.Fatal(err)
	}
	w.Flush()
	if got := out.String(); got != "setup=[REDACTED]\n" {
		t.Fatalf("redaction: %q", got)
	}
}

func TestLineRedactorWithoutSetupKey(t *testing.T) {
	var out bytes.Buffer
	w := &lineRedactor{dst: &out}
	if _, err := w.Write([]byte("ready\n")); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "ready\n" {
		t.Fatalf("unexpected log without setup key: %q", got)
	}
}

func TestLoadConfigReusesStoredIdentityWithoutSetupKey(t *testing.T) {
	dir := t.TempDir()
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "peer.json"), []byte(`{"PrivateKey":"`+key.String()+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"hostname":"Console"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil || cfg.SetupKey != "" || cfg.Hostname != "Console" {
		t.Fatalf("stored identity: %+v %v", cfg, err)
	}
	if got, err := existingPrivateKey(filepath.Join(dir, "peer.json")); err != nil || got != key.String() {
		t.Fatalf("key changed: %v", err)
	}
}

func TestLoadConfigRejectsMalformedStoredIdentity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := loadConfig(path); err == nil {
		t.Fatal("missing identity accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "peer.json"), []byte(`{"PrivateKey":"bad"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := loadConfig(path); err == nil {
		t.Fatal("malformed identity accepted")
	}
}
