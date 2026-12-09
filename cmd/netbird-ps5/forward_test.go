package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testForwardConfig(target string) config {
	return config{GlobalConnectionLimit: 2, TCPForwards: []forwardConfig{{Name: "test", NetbirdPort: 12000, LocalAddress: target, MaxConnections: 2}}, runtime: runtimeOptions{connectTimeout: time.Second, idleTimeout: 2 * time.Second}}
}

func TestForwardBidirectionalHalfClose(t *testing.T) {
	local, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	served := make(chan error, 1)
	go func() {
		conn, err := local.Accept()
		if err != nil {
			served <- err
			return
		}
		defer conn.Close()
		data, err := io.ReadAll(conn)
		if err != nil {
			served <- err
			return
		}
		_, err = conn.Write(append([]byte("ACK:"), data...))
		served <- err
	}()
	var overlay net.Listener
	m := newForwardManager(context.Background(), testForwardConfig(local.Addr().String()), func(string) (net.Listener, error) {
		var err error
		overlay, err = net.Listen("tcp", "127.0.0.1:0")
		return overlay, err
	})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	peer, err := net.Dial("tcp", overlay.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := peer.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := peer.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	response, err := io.ReadAll(peer)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(response, []byte("ACK:hello")) {
		t.Fatalf("response = %q", response)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	if got := m.stats["test"].bytesToLocal.Load(); got != 5 {
		t.Fatalf("to local = %d", got)
	}
	if got := m.stats["test"].bytesToPeer.Load(); got != 9 {
		t.Fatalf("to peer = %d", got)
	}
}

func TestForwardUnavailableLocalService(t *testing.T) {
	cfg := testForwardConfig("127.0.0.1:1")
	var overlay net.Listener
	m := newForwardManager(context.Background(), cfg, func(string) (net.Listener, error) {
		var err error
		overlay, err = net.Listen("tcp", "127.0.0.1:0")
		return overlay, err
	})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	peer, err := net.Dial("tcp", overlay.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	if n, err := peer.Read(buf); n != 0 || err != io.EOF {
		t.Fatalf("read after unavailable target: %d, %v", n, err)
	}
}

func TestEchoConnectionLimitAndShutdown(t *testing.T) {
	cfg := config{GlobalConnectionLimit: 1, Echo: echoConfig{Enabled: true, Port: 12001, MaxConnections: 1}, runtime: runtimeOptions{idleTimeout: time.Second}}
	var overlay net.Listener
	m := newForwardManager(context.Background(), cfg, func(string) (net.Listener, error) {
		var err error
		overlay, err = net.Listen("tcp", "127.0.0.1:0")
		return overlay, err
	})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	first, err := net.Dial("tcp", overlay.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	_ = first.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := first.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 4)
	if _, err := io.ReadFull(first, data); err != nil || string(data) != "ping" {
		t.Fatalf("echo: %q %v", data, err)
	}
	second, err := net.Dial("tcp", overlay.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	_ = second.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := second.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("limit: %d %v", n, err)
	}
	if got := m.stats["echo"].rejected.Load(); got != 1 {
		t.Fatalf("rejected = %d", got)
	}
	m.Stop()
	if got := m.stats["echo"].active.Load(); got != 0 {
		t.Fatalf("active after stop = %d", got)
	}
}

func TestOutboundEchoIntegrity(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	}()
	cfg := config{OutboundTest: outboundTestConfig{Address: listener.Addr().String(), Bytes: 32768}, runtime: runtimeOptions{connectTimeout: time.Second, idleTimeout: 2 * time.Second}}
	latency, n, err := outboundEchoTest(context.Background(), cfg, (&net.Dialer{}).DialContext)
	if err != nil || n != 32768 || latency < 0 {
		t.Fatalf("outbound: latency=%s bytes=%d err=%v", latency, n, err)
	}
}

func TestOutboundDialTimeout(t *testing.T) {
	cfg := config{OutboundTest: outboundTestConfig{Address: "100.64.0.2:19002", Bytes: 64}, runtime: runtimeOptions{connectTimeout: 50 * time.Millisecond, idleTimeout: time.Second}}
	start := time.Now()
	_, _, err := outboundEchoTest(context.Background(), cfg, func(ctx context.Context, _, _ string) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() })
	if err == nil || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("dial timeout: elapsed=%s err=%v", time.Since(start), err)
	}
}

func TestEchoIdleTimeout(t *testing.T) {
	cfg := config{GlobalConnectionLimit: 1, Echo: echoConfig{Enabled: true, Port: 12002, MaxConnections: 1}, runtime: runtimeOptions{idleTimeout: 100 * time.Millisecond}}
	var overlay net.Listener
	m := newForwardManager(context.Background(), cfg, func(string) (net.Listener, error) {
		var err error
		overlay, err = net.Listen("tcp", "127.0.0.1:0")
		return overlay, err
	})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	peer, err := net.Dial("tcp", overlay.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	if n, err := peer.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("idle close: n=%d err=%v", n, err)
	}
}

func TestConfigurationRejectsConflictingAndUnsafeForwards(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	for _, body := range []string{
		`{"setup_key":"test","mode":"unknown"}`,
		`{"setup_key":"test","tcp_forwards":[{"netbird_port":2121,"local_address":"192.0.2.1:2121"}]}`,
		`{"setup_key":"test","tcp_forwards":[{"netbird_port":2121,"local_address":"127.0.0.1:2121"},{"netbird_port":2121,"local_address":"127.0.0.1:8888"}]}`,
		`{"setup_key":"test","echo":{"enabled":true,"port":2121},"tcp_forwards":[{"netbird_port":2121,"local_address":"127.0.0.1:2121"}]}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := loadConfig(path); err == nil {
			t.Fatalf("accepted %s", strings.ReplaceAll(body, "test", "[secret]"))
		}
	}
}

func TestLogRotationAndBackoff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	logger, err := openRotatingLog(path, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"first\n", "second\n", "third\n"} {
		if _, err := logger.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, path + ".1", path + ".2"} {
		if _, err := os.Stat(file); err != nil {
			t.Fatal(err)
		}
	}
	for file, want := range map[string]string{path: "third\n", path + ".1": "second\n", path + ".2": "first\n"} {
		got, err := os.ReadFile(file)
		if err != nil || string(got) != want {
			t.Fatalf("rotated %s: %q %v", file, got, err)
		}
	}
	if nextBackoff(time.Second, 4*time.Second) != 2*time.Second || nextBackoff(3*time.Second, 4*time.Second) != 4*time.Second {
		t.Fatal("backoff bounds")
	}
}

func TestOfflineTrackerResetsAfterReconnect(t *testing.T) {
	var tracker offlineTracker
	start := time.Unix(100, 0)
	if tracker.Observe(false, start, time.Minute) {
		t.Fatal("restarted on first disconnect")
	}
	if tracker.Observe(false, start.Add(59*time.Second), time.Minute) {
		t.Fatal("restarted before threshold")
	}
	if !tracker.Observe(false, start.Add(time.Minute), time.Minute) {
		t.Fatal("failed to restart after threshold")
	}
	if tracker.Observe(true, start.Add(61*time.Second), time.Minute) {
		t.Fatal("restarted while connected")
	}
	if tracker.Observe(false, start.Add(62*time.Second), time.Minute) {
		t.Fatal("did not reset after reconnect")
	}
}
