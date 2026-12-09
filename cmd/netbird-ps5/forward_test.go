package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testForwardConfig(target string) config {
	return config{GlobalConnectionLimit: 2, TCPForwards: []forwardConfig{{Name: "test", NetbirdPort: 12000, LocalAddress: target, MaxConnections: 2}}, runtime: runtimeOptions{connectTimeout: time.Second, idleTimeout: 2 * time.Second}}
}

func exerciseLargeEcho(t *testing.T, cfg config, target string, size int64, readDelay time.Duration) {
	t.Helper()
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
	_ = peer.SetDeadline(time.Now().Add(60 * time.Second))
	chunk := make([]byte, 64<<10)
	for i := range chunk {
		chunk[i] = byte(i*31 + 7)
	}
	expected := sha256.New()
	written := make(chan error, 1)
	go func() {
		for n := int64(0); n < size; {
			part := chunk
			if size-n < int64(len(part)) {
				part = part[:size-n]
			}
			if _, err := peer.Write(part); err != nil {
				written <- err
				return
			}
			_, _ = expected.Write(part)
			n += int64(len(part))
		}
		written <- peer.(*net.TCPConn).CloseWrite()
	}()
	received := sha256.New()
	var n int64
	readBuf := make([]byte, 64<<10)
	for {
		count, err := peer.Read(readBuf)
		if count > 0 {
			_, _ = received.Write(readBuf[:count])
			n += int64(count)
			if readDelay > 0 {
				time.Sleep(readDelay)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if n != size || !bytes.Equal(received.Sum(nil), expected.Sum(nil)) {
		t.Fatalf("%s: received %d/%d bytes, hash match=%t", target, n, size, bytes.Equal(received.Sum(nil), expected.Sum(nil)))
	}
}

func TestEchoLargeBidirectionalTransfer(t *testing.T) {
	if testing.Short() {
		t.Skip("100 MiB transfer")
	}
	cfg := config{GlobalConnectionLimit: 2, Echo: echoConfig{Enabled: true, Port: 19001, MaxConnections: 2}, runtime: runtimeOptions{idleTimeout: 15 * time.Second}}
	exerciseLargeEcho(t, cfg, "echo", 100<<20, 0)
}

func TestEchoSlowReceiverFullDuplex(t *testing.T) {
	cfg := config{GlobalConnectionLimit: 2, Echo: echoConfig{Enabled: true, Port: 19001, MaxConnections: 2}, runtime: runtimeOptions{idleTimeout: 15 * time.Second}}
	exerciseLargeEcho(t, cfg, "slow echo", 16<<20, 2*time.Millisecond)
}

func TestForwardLargeBidirectionalTransfer(t *testing.T) {
	if testing.Short() {
		t.Skip("32 MiB transfer")
	}
	local, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	go func() {
		conn, err := local.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	}()
	cfg := testForwardConfig(local.Addr().String())
	cfg.runtime.idleTimeout = 15 * time.Second
	exerciseLargeEcho(t, cfg, "forward", 32<<20, 0)
}

func TestEchoSlowReceiverAndInterruptedTransfer(t *testing.T) {
	cfg := config{runtime: runtimeOptions{idleTimeout: 100 * time.Millisecond}}
	m := &forwardManager{config: cfg, runtime: cfg.runtime}
	server, peer := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); m.echo(server, &forwardCounters{}, &connectionProgress{}, 1) }()
	go func() { _, _ = peer.Write(make([]byte, 64<<10)) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("slow receiver held echo past write deadline")
	}
	_ = peer.Close()
	_ = server.Close()

	server, peer = net.Pipe()
	done = make(chan struct{})
	go func() { defer close(done); m.echo(server, &forwardCounters{}, &connectionProgress{}, 2) }()
	_ = peer.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("interrupted echo did not stop")
	}
	_ = server.Close()
}

func TestForwardUnidirectionalTransfer(t *testing.T) {
	local, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	received := make(chan int64, 1)
	go func() {
		conn, err := local.Accept()
		if err != nil {
			received <- -1
			return
		}
		defer conn.Close()
		n, _ := io.Copy(io.Discard, conn)
		received <- n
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
	_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := peer.Write(make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	if err := peer.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if n, err := io.Copy(io.Discard, peer); err != nil || n != 0 {
		t.Fatalf("unexpected response: %d %v", n, err)
	}
	if n := <-received; n != 1<<20 {
		t.Fatalf("local received %d", n)
	}
}

func TestEchoConcurrentConnections(t *testing.T) {
	cfg := config{GlobalConnectionLimit: 4, Echo: echoConfig{Enabled: true, Port: 19001, MaxConnections: 4}, runtime: runtimeOptions{idleTimeout: 2 * time.Second}}
	var overlay net.Listener
	m := newForwardManager(context.Background(), cfg, func(string) (net.Listener, error) {
		var err error
		overlay, err = net.Listen("tcp", "127.0.0.1:0")
		return overlay, err
	})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errors := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			peer, err := net.Dial("tcp", overlay.Addr().String())
			if err != nil {
				errors <- err
				return
			}
			defer peer.Close()
			_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
			payload := bytes.Repeat([]byte("abcd"), 8192)
			if _, err := peer.Write(payload); err != nil {
				errors <- err
				return
			}
			got := make([]byte, len(payload))
			if _, err := io.ReadFull(peer, got); err != nil {
				errors <- err
				return
			}
			if !bytes.Equal(got, payload) {
				errors <- fmt.Errorf("concurrent echo mismatch")
			}
		}()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
	m.Stop()
	if got := m.stats["echo"].active.Load(); got != 0 {
		t.Fatalf("active after stop: %d", got)
	}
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

func TestForwardBrowserStyleIdleConnectionsReleaseLimit(t *testing.T) {
	local, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	go func() {
		for {
			c, err := local.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	cfg := testForwardConfig(local.Addr().String())
	cfg.GlobalConnectionLimit = 8
	cfg.TCPForwards[0].MaxConnections = 4
	cfg.TCPForwards[0].idleTimeout = 150 * time.Millisecond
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
	var held []net.Conn
	defer func() {
		for _, c := range held {
			_ = c.Close()
		}
	}()
	for i := 0; i < 4; i++ {
		c, err := net.Dial("tcp", overlay.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte{'x'}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	fifth, err := net.Dial("tcp", overlay.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = fifth.SetReadDeadline(time.Now().Add(time.Second))
	if n, err := fifth.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("fifth connection: n=%d err=%v", n, err)
	}
	_ = fifth.Close()
	deadline := time.Now().Add(2 * time.Second)
	for m.stats["test"].active.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if m.stats["test"].active.Load() != 0 {
		t.Fatal("idle browser connections retained limit")
	}
	fresh, err := net.Dial("tcp", overlay.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	_ = fresh.SetDeadline(time.Now().Add(time.Second))
	if _, err := fresh.Write([]byte{'z'}); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	if _, err := io.ReadFull(fresh, b); err != nil || b[0] != 'z' {
		t.Fatalf("limit not recovered: %q %v", b, err)
	}
}

func TestPerForwardIdleTimeoutValidation(t *testing.T) {
	cfg := config{TCPForwards: []forwardConfig{{Name: "web", NetbirdPort: 18888, LocalAddress: "127.0.0.1:8888", IdleTimeout: "500ms"}}}
	if err := cfg.validateRuntime(); err == nil {
		t.Fatal("accepted subsecond idle timeout")
	}
	cfg.TCPForwards[0].IdleTimeout = "20s"
	if err := cfg.validateRuntime(); err != nil {
		t.Fatal(err)
	}
	if cfg.TCPForwards[0].idleTimeout != 20*time.Second {
		t.Fatal("per-rule idle timeout was not parsed")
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
