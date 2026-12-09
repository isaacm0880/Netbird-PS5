package main

import (
	"bytes"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/netbirdio/netbird/client/embed"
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
	if cfg.Hostname != "PS5" || cfg.Mode != "diagnostic" || len(cfg.TCPForwards) != 0 || cfg.Echo.Enabled || startup != 90*time.Second || diagnostic != 60*time.Second {
		t.Fatalf("defaults: %+v %s %s", cfg, startup, diagnostic)
	}
	if !cfg.notificationsEnabled() {
		t.Fatal("notifications should default to enabled")
	}
	if err := os.WriteFile(path, []byte(body+` {}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := loadConfig(path); err == nil {
		t.Fatal("multiple values accepted")
	}
}

func TestNotificationConfigurationAndAssignedIP(t *testing.T) {
	dir := t.TempDir()
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "peer.json"), []byte(`{"PrivateKey":"`+key.String()+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"notifications":false,"mode":"service"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.notificationsEnabled() {
		t.Fatal("notifications:false ignored")
	}
	if notifyConnected(false, "") || notifyConnected(false, "not-an-ip") {
		t.Fatal("invalid assigned IP accepted")
	}
	if !notifyConnected(false, "100.64.1.2") {
		t.Fatal("valid overlay IP rejected")
	}
	ip, ok := notificationIP("100.64.1.2/16")
	if !ok || ip.String() != "100.64.1.2" {
		t.Fatalf("CIDR assigned IP not parsed: %s %t", ip, ok)
	}
	if !notifyConnected(false, "100.64.1.2/16") {
		t.Fatal("NetBird CIDR assigned IP rejected")
	}
	var notificationLog bytes.Buffer
	previousOutput := log.Writer()
	log.SetOutput(&notificationLog)
	defer log.SetOutput(previousOutput)
	if !notifyConnected(true, "100.64.1.2/16") {
		t.Fatal("CIDR notification was not attempted")
	}
	if !strings.Contains(notificationLog.String(), "event=connected attempt API=/dev/notification0") {
		t.Fatalf("missing notification attempt: %s", notificationLog.String())
	}
	if _, ok := notificationIP("100.64.1.2/garbage"); ok {
		t.Fatal("malformed CIDR accepted")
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

func TestServiceConfigReusesStoredIdentity(t *testing.T) {
	dir := t.TempDir()
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "peer.json"), []byte(`{"PrivateKey":"`+key.String()+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"mode":"service","hostname":"PS5"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil || cfg.Mode != "service" || cfg.SetupKey != "" {
		t.Fatalf("service identity: %+v %v", cfg, err)
	}
	if got, err := existingPrivateKey(filepath.Join(dir, "peer.json")); err != nil || got != key.String() {
		t.Fatalf("identity changed: %v", err)
	}
}

func TestRotatingLogRejectsUnsafeExistingPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "netbird.log")
	if err := os.WriteFile(path, []byte("older logs\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := openRotatingLog(path, 1024, 2); err == nil || !strings.Contains(err.Error(), "owner-only") {
		t.Fatalf("unsafe log was accepted: %v", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := openRotatingLog(path, 1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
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

func TestEmbeddedIdentitySurvivesRestartWithSSHDisabled(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peer.json")
	opts := embed.Options{SetupKey: "test-registration-key", ConfigPath: path, StatePath: filepath.Join(dir, "state.json"), DisableSSHServer: true, LogOutput: io.Discard}
	first, err := embed.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := first.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	if initial.PrivateKey == "" || initial.AuthKey == "" || initial.SSHKey == "" {
		t.Fatal("identity incomplete")
	}
	opts.SetupKey = ""
	opts.PrivateKey = initial.PrivateKey
	second, err := embed.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	reused, err := second.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	if reused.PrivateKey != initial.PrivateKey || reused.AuthKey != initial.AuthKey || reused.SSHKey != initial.SSHKey {
		t.Fatal("stored identity changed")
	}
	if reused.ServerSSHAllowed == nil || *reused.ServerSSHAllowed {
		t.Fatal("embedded SSH server allowed")
	}
}
