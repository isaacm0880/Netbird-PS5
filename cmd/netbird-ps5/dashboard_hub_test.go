package main

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFirstTimeSetupSubmissionAndCredentialRemoval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if _, err := ensureDefaultConfig(path); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	h := newDashboardHub(cfg, netip.MustParseAddr("192.168.0.212"), path)
	before := h.handle(webRequest{action: "status"})
	if before.value.(webStatusView).Phase != "setup_required" {
		t.Fatal("fresh setup status unavailable")
	}
	bad := h.handle(webRequest{action: "setup", setup: setupInput{Hostname: "PS5", ManagementURL: "http://insecure.invalid", SetupKey: "secret"}})
	if bad.err == nil {
		t.Fatal("HTTP management URL accepted")
	}
	result := h.handle(webRequest{action: "setup", setup: setupInput{Hostname: "PS5", ManagementURL: "https://api.netbird.io:443", SetupKey: "test-setup-key", ForwardMode: "manual"}})
	if result.err != nil {
		t.Fatal(result.err)
	}
	stored, _, _, err := loadConfig(path)
	if err != nil || stored.SetupKey != "test-setup-key" || !stored.SetupPending {
		t.Fatalf("enrollment config: %v %+v", err, stored)
	}
	view := h.handle(webRequest{action: "config"}).value.(webRuleView)
	if strings.Contains(view.ManagementURL, "test-setup-key") {
		t.Fatal("setup key leaked")
	}
	registered, err := persistRegisteredConfig(path, stored)
	if err != nil || registered.SetupPending || registered.SetupKey != "" {
		t.Fatalf("registration cleanup: %v %+v", err, registered)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "test-setup-key") {
		t.Fatal("stored setup key remained")
	}
}

func TestConnectionControlsPreserveSetupRequirement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if _, err := ensureDefaultConfig(path); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	h := newDashboardHub(cfg, netip.Addr{}, path)
	if result := h.handle(webRequest{action: "connection", control: "connect"}); result.err == nil {
		t.Fatal("connected without setup key")
	}
	if result := h.handle(webRequest{action: "connection", control: "disconnect"}); result.err != nil {
		t.Fatal(result.err)
	}
	if got := <-h.control; got != "disconnect" {
		t.Fatalf("control=%s", got)
	}
}

func TestAdvancedSettingsValidationAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if _, err := ensureDefaultConfig(path); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	h := newDashboardHub(cfg, netip.Addr{}, path)
	input := advancedInput{Hostname: "Living-Room-PS5", ManagementURL: "http://unsafe.invalid", LogLevel: "info", GlobalConnectionLimit: 32, GlobalUDPSessionLimit: 64, ConnectTimeout: "5s", IdleTimeout: "2m", ResourceInterval: "30s", LogMaxBytes: 1 << 20, LogBackups: 3}
	before, _ := os.ReadFile(path)
	if got := h.handle(webRequest{action: "advanced", advanced: input}); got.err == nil {
		t.Fatal("HTTP management URL accepted")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("invalid settings changed persistent config")
	}
	input.ManagementURL = "https://api.netbird.io:443"
	if got := h.handle(webRequest{action: "advanced", advanced: input}); got.err != nil {
		t.Fatal(got.err)
	}
	stored, _, _, err := loadConfig(path)
	if err != nil || stored.Hostname != input.Hostname || stored.ManagementURL != input.ManagementURL || !stored.SetupPending {
		t.Fatalf("settings not persisted safely: %v %+v", err, stored)
	}
}

func TestUDPRulesValidateBeforePersisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if _, err := ensureDefaultConfig(path); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	h := newDashboardHub(cfg, netip.Addr{}, path)
	before, _ := os.ReadFile(path)
	bad := []udpForwardConfig{{Name: "bad", NetbirdPort: 8888, LocalAddress: "8.8.8.8:8888"}}
	if result := h.handle(webRequest{action: "udp_rules", udpRules: bad}); result.err == nil {
		t.Fatal("remote LAN proxy rule accepted")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("invalid UDP rule changed config")
	}
	good := []udpForwardConfig{{Name: "local", NetbirdPort: 8888, LocalAddress: "127.0.0.1:8888"}}
	if result := h.handle(webRequest{action: "udp_rules", udpRules: good}); result.err != nil {
		t.Fatal(result.err)
	}
	stored, _, _, err := loadConfig(path)
	if err != nil || len(stored.UDPForwards) != 1 {
		t.Fatalf("UDP rule not saved: %v", err)
	}
}

func TestIdentityResetRequiresTypedConfirmation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if _, err := ensureDefaultConfig(path); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetupPending = false
	h := newDashboardHub(cfg, netip.Addr{}, path)
	if result := h.handle(webRequest{action: "identity_reset", confirmation: "RESET"}); result.err == nil {
		t.Fatal("reset accepted without full confirmation")
	}
	if result := h.handle(webRequest{action: "identity_reset", confirmation: "RESET PEER IDENTITY"}); result.err != nil {
		t.Fatal(result.err)
	}
	if action := <-h.control; action != "identity_reset" {
		t.Fatalf("queued action=%s", action)
	}
}
