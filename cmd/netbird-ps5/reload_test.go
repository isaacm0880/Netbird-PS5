package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func taggedService(t *testing.T, tag byte) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 1)
				for {
					if _, err := io.ReadFull(c, buf); err != nil {
						return
					}
					if _, err := c.Write([]byte{tag}); err != nil {
						return
					}
				}
			}()
		}
	}()
	return l
}

func TestReloadForwardingPreservesConnectionsAndChangesTarget(t *testing.T) {
	old := taggedService(t, 'A')
	defer old.Close()
	next := taggedService(t, 'B')
	defer next.Close()
	cfg := testForwardConfig(old.Addr().String())
	var mu sync.Mutex
	addresses := map[int]string{}
	m := newForwardManager(context.Background(), cfg, func(address string) (net.Listener, error) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			var port int
			if strings.Contains(address, "12000") {
				port = 12000
			} else {
				port = 12001
			}
			mu.Lock()
			addresses[port] = l.Addr().String()
			mu.Unlock()
		}
		return l, err
	})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	oldConn, err := net.Dial("tcp", addresses[12000])
	if err != nil {
		t.Fatal(err)
	}
	defer oldConn.Close()
	check := func(c net.Conn, want byte) {
		t.Helper()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte{'x'}); err != nil {
			t.Fatal(err)
		}
		var b [1]byte
		if _, err := io.ReadFull(c, b[:]); err != nil {
			t.Fatal(err)
		}
		if b[0] != want {
			t.Fatalf("got %q, want %q", b[0], want)
		}
	}
	check(oldConn, 'A')
	changed := cfg
	changed.TCPForwards = []forwardConfig{{Name: "test", NetbirdPort: 12000, LocalAddress: next.Addr().String(), MaxConnections: 2}}
	if err := m.ReloadForwarding(changed); err != nil {
		t.Fatal(err)
	}
	check(oldConn, 'A')
	newConn, err := net.Dial("tcp", addresses[12000])
	if err != nil {
		t.Fatal(err)
	}
	defer newConn.Close()
	check(newConn, 'B')
	if got := m.stats["test"].active.Load(); got != 2 {
		t.Fatalf("active=%d, want 2", got)
	}
}

func TestReloadForwardingRollbackAndRemoval(t *testing.T) {
	cfg := config{GlobalConnectionLimit: 2, Echo: echoConfig{Enabled: true, Port: 12000, MaxConnections: 2}, runtime: runtimeOptions{idleTimeout: time.Second}}
	var first net.Listener
	m := newForwardManager(context.Background(), cfg, func(address string) (net.Listener, error) {
		if strings.Contains(address, "12001") {
			return nil, errors.New("injected bind failure")
		}
		var err error
		first, err = net.Listen("tcp", "127.0.0.1:0")
		return first, err
	})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	changed := cfg
	changed.Echo.Port = 12001
	if err := m.ReloadForwarding(changed); err == nil {
		t.Fatal("expected bind failure")
	}
	if m.config.Echo.Port != 12000 || len(m.listeners) != 1 {
		t.Fatal("failed reload changed live configuration")
	}
	c, err := net.Dial("tcp", first.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(time.Second))
	if _, err := c.Write([]byte("ok")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 2)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "ok" {
		t.Fatalf("original listener failed: %q %v", b, err)
	}
	_ = c.Close()
	changed = cfg
	changed.Echo = echoConfig{}
	if err := m.ReloadForwarding(changed); err != nil {
		t.Fatal(err)
	}
	if len(m.listeners) != 0 {
		t.Fatal("removed listener remains active")
	}
}

func TestReloadRequiresRestartForEngineChanges(t *testing.T) {
	cfg := testForwardConfig("127.0.0.1:8888")
	next := cfg
	next.TCPForwards = []forwardConfig{{Name: "new", NetbirdPort: 12001, LocalAddress: "127.0.0.1:8888", MaxConnections: 2}}
	if err := reloadableConfig(cfg, next); err != nil {
		t.Fatal(err)
	}
	allowed := next
	enabled := false
	allowed.Notifications = &enabled
	allowed.NotificationLossAfter = "30s"
	allowed.runtime.notificationLossAfter = 30 * time.Second
	if err := reloadableConfig(cfg, allowed); err != nil {
		t.Fatalf("notification change requires restart: %v", err)
	}
	next.ManagementURL = "https://different.example"
	if err := reloadableConfig(cfg, next); err == nil {
		t.Fatal("engine change accepted")
	}
	empty := config{GlobalConnectionLimit: 2}
	m := newForwardManager(context.Background(), empty, nil)
	defer m.Stop()
	if err := m.ReloadForwarding(cfg); err == nil {
		t.Fatal("inbound enabled without engine restart")
	}
}

func TestReloadFromFileValidatesBeforeApply(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"setup_key":"test","mode":"service","echo":{"enabled":true,"port":12000}}`)
	cfg, _, _, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	m := newForwardManager(context.Background(), cfg, func(string) (net.Listener, error) {
		return net.Listen("tcp", "127.0.0.1:0")
	})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	before, err := configFingerprint(path)
	if err != nil {
		t.Fatal(err)
	}
	write(`{"setup_key":"test","mode":"service","echo":{"enabled":true,"port":12001},"bad":true}`)
	if err := reloadServiceConfig(m, path, "test"); err == nil {
		t.Fatal("invalid config applied")
	}
	if m.config.Echo.Port != 12000 || len(m.listeners) != 1 {
		t.Fatal("invalid reload modified listeners")
	}
	write(`{"setup_key":"test","mode":"service","echo":{"enabled":true,"port":12001}}`)
	after, err := configFingerprint(path)
	if err != nil || after == before {
		t.Fatal("config fingerprint unchanged")
	}
	if err := reloadServiceConfig(m, path, "test"); err != nil {
		t.Fatal(err)
	}
	if m.config.Echo.Port != 12001 || len(m.listeners) != 1 {
		t.Fatal("valid reload not applied")
	}
}

func TestReloadClosesStagedListenersAfterPartialBindFailure(t *testing.T) {
	cfg := config{GlobalConnectionLimit: 4, Echo: echoConfig{Enabled: true, Port: 12000, MaxConnections: 2}, runtime: runtimeOptions{idleTimeout: time.Second}}
	var staged net.Listener
	m := newForwardManager(context.Background(), cfg, func(address string) (net.Listener, error) {
		if strings.Contains(address, "12002") {
			return nil, errors.New("second bind failed")
		}
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if strings.Contains(address, "12001") {
			staged = l
		}
		return l, err
	})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	next := cfg
	next.TCPForwards = []forwardConfig{
		{Name: "one", NetbirdPort: 12001, LocalAddress: "127.0.0.1:8888", MaxConnections: 2},
		{Name: "two", NetbirdPort: 12002, LocalAddress: "127.0.0.1:8888", MaxConnections: 2},
	}
	if err := m.ReloadForwarding(next); err == nil {
		t.Fatal("expected partial bind failure")
	}
	if len(m.listeners) != 1 || m.config.Echo.Port != 12000 {
		t.Fatal("old configuration changed")
	}
	if staged == nil {
		t.Fatal("first staged listener not opened")
	}
	if _, err := staged.Accept(); err == nil {
		t.Fatal("staged listener remained open")
	}
}
