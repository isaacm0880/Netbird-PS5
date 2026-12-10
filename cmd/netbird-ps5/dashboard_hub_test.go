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
