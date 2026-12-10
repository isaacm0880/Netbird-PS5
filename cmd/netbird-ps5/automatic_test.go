package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAutomaticPortPolicy(t *testing.T) {
	cfg := config{ForwardMode: "automatic", Web: webConfig{Port: 19080}, Echo: echoConfig{Enabled: true, Port: 19001}, AutoExcludedPorts: []int{9021}, AutoPortRanges: []portRange{{From: 8000, To: 10000}}}
	for _, tc := range []struct {
		port uint16
		want bool
	}{{8888, true}, {8084, true}, {9021, false}, {19080, false}, {19001, false}, {22, false}, {0, false}} {
		if got := automaticPortAllowed(cfg, tc.port); got != tc.want {
			t.Errorf("port %d: got %t want %t", tc.port, got, tc.want)
		}
	}
	cfg.ForwardMode = "disabled"
	if automaticPortAllowed(cfg, 8888) {
		t.Fatal("disabled mode accepted automatic port")
	}
}

func TestAutomaticTCPForwardsToSameLocalPort(t *testing.T) {
	local, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	go func() {
		c, err := local.Accept()
		if err == nil {
			defer c.Close()
			_, _ = io.Copy(c, c)
		}
	}()
	port := local.Addr().(*net.TCPAddr).Port
	cfg := config{ForwardMode: "automatic", AutoLocalIP: "127.0.0.1", GlobalConnectionLimit: 2, runtime: runtimeOptions{connectTimeout: time.Second, idleTimeout: time.Second}}
	m := newForwardManager(context.Background(), cfg, nil)
	defer m.Stop()
	server, peer := net.Pipe()
	defer peer.Close()
	m.handleAutomatic(server, uint16(port))
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := peer.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(peer, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("echo=%q err=%v", buf, err)
	}
	if len(m.autoLive) != 1 || len(m.stats) != 1 {
		t.Fatal("automatic per-port state missing")
	}
}

func TestAutomaticUDPSessionAndCleanup(t *testing.T) {
	local, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	go func() {
		buf := make([]byte, 100)
		n, addr, err := local.ReadFromUDP(buf)
		if err == nil {
			_, _ = local.WriteToUDP(buf[:n], addr)
		}
	}()
	port := local.LocalAddr().(*net.UDPAddr).Port
	cfg := config{ForwardMode: "automatic", AutoLocalIP: "127.0.0.1", GlobalUDPSessionLimit: 2, runtime: runtimeOptions{connectTimeout: time.Second, idleTimeout: time.Second}}
	m := newUDPForwardManager(context.Background(), cfg, nil, nil)
	source := newForwardManager(context.Background(), cfg, nil)
	m.autoConfig = &source.autoConfig
	defer m.Stop()
	defer source.Stop()
	server, peer := net.Pipe()
	defer peer.Close()
	m.handleAutomatic(server, uint16(port))
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := peer.Write([]byte("udp")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 3)
	if _, err := io.ReadFull(peer, buf); err != nil || string(buf) != "udp" {
		t.Fatalf("reply=%q err=%v", buf, err)
	}
	_ = peer.Close()
	m.Stop()
	if len(m.global) != 0 || len(m.autoSessions) != 0 {
		t.Fatal("UDP session leaked")
	}
}

func TestDashboardSessionLoginAndRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web-token")
	token, err := webToken(path)
	if err != nil {
		t.Fatal(err)
	}
	dashboardToken.Store(token)
	handler := webSecurity(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("protected")) }))
	req := httptest.NewRequest("GET", "http://example.test/api/status", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatalf("unauthorized=%d", w.Code)
	}
	login := httptest.NewRequest("POST", "http://example.test/api/login", strings.NewReader(`{"code":"`+token+`"}`))
	login.RemoteAddr = "127.0.0.1:1234"
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("X-NetBird-Request", "1")
	login.Header.Set("Origin", "http://example.test")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, login)
	if w.Code != 200 || len(w.Result().Cookies()) == 0 {
		t.Fatalf("login=%d %s", w.Code, w.Body.String())
	}
	cookie := w.Result().Cookies()[0]
	req = httptest.NewRequest("GET", "http://example.test/api/status", nil)
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != 200 || w.Body.String() != "protected" {
		t.Fatalf("session=%d", w.Code)
	}
	next, err := rotateWebToken(path)
	if err != nil || next == token {
		t.Fatalf("rotation: %v", err)
	}
	dashboardToken.Store(next)
	req = httptest.NewRequest("GET", "http://example.test/api/auth-state", nil)
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), `"authenticated":false`) {
		t.Fatal("old session survived credential rotation")
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("token permissions: %v", err)
	}
}

func TestPairingCodeExpiresAndCanBeRevoked(t *testing.T) {
	code, err := newPairingCode()
	if err != nil || len(code) != 26 || !validPairingCode(code) {
		t.Fatalf("pairing generation: %v", err)
	}
	if validPairingCode(code + "A") {
		t.Fatal("invalid pairing code accepted")
	}
	dashboardPairing.Store(&pairingState{code: code, until: time.Now().Add(-time.Second)})
	if validPairingCode(code) {
		t.Fatal("expired pairing code accepted")
	}
	dashboardPairing.Store(&pairingState{code: code, until: time.Now().Add(time.Minute)})
	disablePairing()
	if validPairingCode(code) {
		t.Fatal("revoked pairing code accepted")
	}
}

func TestAutomaticConfigurationValidation(t *testing.T) {
	cfg := config{Mode: "service", ForwardMode: "automatic", Web: webConfig{LanEnabled: true, Port: 19080}, AutoExcludedPorts: []int{9021}, AutoPortRanges: []portRange{{From: 1024, To: 65535}}, GlobalConnectionLimit: 2}
	if err := cfg.validateRuntime(); err != nil {
		t.Fatal(err)
	}
	if cfg.AutoLocalIP != "127.0.0.1" {
		t.Fatal("automatic destination must default to loopback")
	}
	cfg.AutoExcludedPorts = []int{9021, 9021}
	if err := cfg.validateRuntime(); err == nil {
		t.Fatal("duplicate exclusion accepted")
	}
	cfg.AutoExcludedPorts = nil
	cfg.TCPForwards = []forwardConfig{{Name: "dashboard", NetbirdPort: 19080, LocalAddress: "127.0.0.1:" + strconv.Itoa(8888)}}
	if err := cfg.validateRuntime(); err == nil {
		t.Fatal("dashboard port override accepted")
	}
}

func TestDisabledModeHasNoServiceListeners(t *testing.T) {
	cfg := config{ForwardMode: "disabled", Echo: echoConfig{Enabled: true, Port: 19001}, TCPForwards: []forwardConfig{{Name: "web", NetbirdPort: 8888, LocalAddress: "127.0.0.1:8888"}}}
	if serviceInbound(cfg) {
		t.Fatal("disabled mode still advertises service inbound")
	}
	m := newForwardManager(context.Background(), cfg, nil)
	defer m.Stop()
	if len(m.specs(cfg)) != 0 {
		t.Fatal("disabled mode opened service listeners")
	}
}

func TestAutomaticPortCachesEvictInactiveEntries(t *testing.T) {
	cfg := config{ForwardMode: "automatic", AutoLocalIP: "127.0.0.1", GlobalConnectionLimit: 2, GlobalUDPSessionLimit: 2, runtime: runtimeOptions{connectTimeout: 20 * time.Millisecond, idleTimeout: time.Second}}
	tcp := newForwardManager(context.Background(), cfg, nil)
	for port := 2000; port < 2256; port++ {
		tcp.autoLive[port] = &liveListener{}
		tcp.stats[fmt.Sprintf("auto-%d", port)] = &forwardCounters{}
	}
	server, peer := net.Pipe()
	tcp.handleAutomatic(server, 2256)
	_ = peer.Close()
	if len(tcp.autoLive) != 256 || tcp.autoLive[2256] == nil {
		t.Fatal("inactive TCP port was not evicted")
	}
	tcp.Stop()
	udp := newUDPForwardManager(context.Background(), cfg, nil, nil)
	udp.autoConfig = &tcp.autoConfig
	for port := 3000; port < 3256; port++ {
		udp.autoStats[port] = &udpCounters{}
		udp.autoPorts[port] = 0
	}
	server, peer = net.Pipe()
	udp.handleAutomatic(server, 3256)
	_ = peer.Close()
	if len(udp.autoStats) != 256 || udp.autoStats[3256] == nil {
		t.Fatal("inactive UDP port was not evicted")
	}
	udp.Stop()
}
