package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLANDashboardAvailableWithoutNetBird(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if _, err := ensureDefaultConfig(path); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Web.Port = listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	off := false
	cfg.Notifications = &off
	hub := newDashboardHub(cfg, netip.MustParseAddr("127.0.0.1"), path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server, err := startLANDashboard(ctx, cfg, hub, netip.MustParseAddr("127.0.0.1"), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} // test-only self-signed certificate
	base := fmt.Sprintf("https://127.0.0.1:%d", cfg.Web.Port)
	resp, err := client.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "Dashboard sign in") {
		t.Fatalf("shell status=%d", resp.StatusCode)
	}
	resp, err = client.Get(base + "/api/auth-state")
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]bool
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if state["authenticated"] {
		t.Fatal("fresh browser authenticated")
	}
	code, err := webToken(filepath.Join(dir, "web-token"))
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest("POST", base+"/api/login", strings.NewReader(fmt.Sprintf(`{"code":%q}`, code)))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-NetBird-Request", "1")
	request.Header.Set("Origin", base)
	resp, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("login status=%d", resp.StatusCode)
	}
	cookie := resp.Cookies()[0]
	for _, phase := range []string{"setup_required", "reconnecting", "connection_failed"} {
		hub.setPhase(phase, "test failure")
		request, err = http.NewRequest("GET", base+"/api/status", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.AddCookie(cookie)
		resp, err = client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		var status webStatusView
		_ = json.NewDecoder(resp.Body).Decode(&status)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || status.Phase != phase {
			t.Fatalf("phase %s status=%d got=%s", phase, resp.StatusCode, status.Phase)
		}
	}
	st, err := os.Stat(filepath.Join(dir, "dashboard-key.pem"))
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("TLS key permissions: %v", err)
	}
}
