package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWebTokenAndAuthenticatedOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web-token")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests := make(chan webRequest)
	go func() {
		for {
			select {
			case req := <-requests:
				req.reply <- webResponse{value: map[string]bool{"ok": true}}
			case <-ctx.Done():
				return
			}
		}
	}()
	var listener net.Listener
	cfg := config{Web: webConfig{Enabled: true, Port: 19080}}
	web, err := startWeb(ctx, cfg, func(string) (net.Listener, error) {
		var err error
		listener, err = net.Listen("tcp", "127.0.0.1:0")
		return listener, err
	}, requests, path)
	if err != nil {
		t.Fatal(err)
	}
	defer web.Stop()
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("token file permissions: %v %v", st, err)
	}
	token, err := webToken(path)
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + listener.Addr().String()
	client := &http.Client{Timeout: time.Second}
	request := func(method, path, body string, auth bool, headers map[string]string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if auth {
			req.SetBasicAuth("netbird", token)
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := request("GET", "/api/status", "", false, nil)
	if resp.StatusCode != 401 {
		t.Fatalf("anonymous status=%d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	resp = request("GET", "/api/status", "", true, nil)
	data, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(data), `"ok":true`) {
		t.Fatalf("authenticated status=%d body=%s", resp.StatusCode, data)
	}
	resp = request("POST", "/api/rules", `{"tcp_forwards":[],"echo":{"enabled":false}}`, true, map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != 403 {
		t.Fatalf("missing CSRF header status=%d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	resp = request("POST", "/api/rules", `{"tcp_forwards":[],"echo":{"enabled":false}}`, true, map[string]string{"Content-Type": "application/json", "X-NetBird-Request": "1", "Origin": "http://attacker.invalid"})
	if resp.StatusCode != 403 {
		t.Fatalf("foreign origin status=%d", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

func TestWebTokenRejectsSymlinkAndWeakPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	if err := os.WriteFile(path, []byte(strings.Repeat("a", 64)), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := webToken(path); err == nil {
		t.Fatal("world-readable token accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := webToken(link); err == nil {
		t.Fatal("symlink token accepted")
	}
}

func TestLimitedWebConnectionReleasesOnce(t *testing.T) {
	left, right := net.Pipe()
	defer right.Close()
	owner := &limitListener{sem: make(chan struct{}, 1)}
	owner.sem <- struct{}{}
	owner.active.Store(1)
	c := &limitConn{Conn: left, owner: owner}
	_ = c.Close()
	_ = c.Close()
	if owner.active.Load() != 0 || len(owner.sem) != 0 {
		t.Fatal("web connection slot leaked or released twice")
	}
}

func TestWebLogTailFiltersSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	body := "2026/12/09 22:00:00 resource stats: pid=1 uptime=3s\n2026/12/09 22:00:00 setup_key=SECRET\n2026/12/09 22:00:00 peer private key SECRET\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	view, err := safeLogTail(path, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(view, "resource stats:") || strings.Contains(view, "SECRET") {
		t.Fatalf("unsafe log view: %q", view)
	}
}

func TestWebConfigRequiresServiceAndPortIsolation(t *testing.T) {
	cfg := config{Mode: "diagnostic", Web: webConfig{Enabled: true}}
	if err := cfg.validateRuntime(); err == nil {
		t.Fatal("web enabled in diagnostic mode")
	}
	cfg.Mode = "service"
	cfg.TCPForwards = []forwardConfig{{Name: "web-conflict", NetbirdPort: 19080, LocalAddress: "127.0.0.1:8888"}}
	if err := cfg.validateRuntime(); err == nil {
		t.Fatal("web port conflicts with forward")
	}
	cfg.TCPForwards = nil
	if err := cfg.validateRuntime(); err != nil {
		t.Fatal(err)
	}
	if cfg.Web.Port != 19080 {
		t.Fatal("web default port incorrect")
	}
}

func TestWebRuleEditUsesValidatedReloadAndRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	original := []byte(`{"setup_key":"secret","mode":"service","web":{"enabled":true,"port":19080},"echo":{"enabled":true,"port":19001}}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	m := newForwardManager(context.Background(), cfg, func(address string) (net.Listener, error) {
		if strings.Contains(address, "18889") {
			return nil, errors.New("injected bind failure")
		}
		return net.Listen("tcp", "127.0.0.1:0")
	})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	hash, err := configFingerprint(path)
	if err != nil {
		t.Fatal(err)
	}
	next := m.config
	next.TCPForwards = []forwardConfig{{Name: "webfiles", NetbirdPort: 18888, LocalAddress: "127.0.0.1:8888", MaxConnections: 4}}
	if err := next.validateRuntime(); err != nil {
		t.Fatal(err)
	}
	if err := applyWebConfig(m, next, path, &hash); err != nil {
		t.Fatal(err)
	}
	if len(m.listeners) != 2 || len(m.config.TCPForwards) != 1 {
		t.Fatal("web rule not applied")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"setup_key": "secret"`)) {
		t.Fatal("web update lost stored setup key")
	}
	bad := m.config
	bad.TCPForwards = []forwardConfig{{Name: "webfiles", NetbirdPort: 18889, LocalAddress: "127.0.0.1:8888", MaxConnections: 4}}
	if err := bad.validateRuntime(); err != nil {
		t.Fatal(err)
	}
	if err := applyWebConfig(m, bad, path, &hash); err == nil {
		t.Fatal("bind failure accepted")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, data) {
		t.Fatal("failed web update changed config file")
	}
	if len(m.listeners) != 2 || m.config.TCPForwards[0].NetbirdPort != 18888 {
		t.Fatal("failed web update changed listeners")
	}
	view := webRuleView{TCPForwards: m.config.TCPForwards, Echo: m.config.Echo}
	encoded, _ := json.Marshal(view)
	if bytes.Contains(encoded, []byte("secret")) || bytes.Contains(encoded, []byte("setup_key")) {
		t.Fatal("web view exposed credentials")
	}
}
