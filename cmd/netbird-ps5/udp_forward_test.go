package main

import (
	"context"
	"net"
	"testing"
	"time"
)

func udpTarget(t *testing.T, echo bool) net.PacketConn {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if echo {
				_, _ = pc.WriteTo(buf[:n], addr)
			}
		}
	}()
	return pc
}

func TestUDPForwardBidirectionalAndCleanup(t *testing.T) {
	local := udpTarget(t, true)
	defer local.Close()
	cfg := config{GlobalUDPSessionLimit: 2, UDPForwards: []udpForwardConfig{{Name: "test-udp", NetbirdPort: 12000, LocalAddress: local.LocalAddr().String(), MaxSessions: 2, idleTimeout: 100 * time.Millisecond}}}
	var overlay net.PacketConn
	m := newUDPForwardManager(context.Background(), cfg, func(string) (net.PacketConn, error) {
		var err error
		overlay, err = net.ListenPacket("udp", "127.0.0.1:0")
		return overlay, err
	}, nil)
	if err := m.Start(cfg); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	peer, err := net.Dial("udp", overlay.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(time.Second))
	if _, err := peer.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if n, err := peer.Read(buf); err != nil || n != 5 || string(buf) != "hello" {
		t.Fatalf("UDP echo: %q %v", buf[:n], err)
	}
	deadline := time.Now().Add(time.Second)
	for m.stats["test-udp"].active.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if m.stats["test-udp"].active.Load() != 0 {
		t.Fatal("idle UDP session retained")
	}
	if m.stats["test-udp"].bytesToLocal.Load() != 5 || m.stats["test-udp"].bytesToPeer.Load() != 5 {
		t.Fatal("UDP byte counters incorrect")
	}
}

func TestUDPSessionLimitAndStop(t *testing.T) {
	local := udpTarget(t, false)
	defer local.Close()
	cfg := config{GlobalUDPSessionLimit: 1, UDPForwards: []udpForwardConfig{{Name: "test-udp", NetbirdPort: 12000, LocalAddress: local.LocalAddr().String(), MaxSessions: 1, idleTimeout: 5 * time.Second}}}
	var overlay net.PacketConn
	m := newUDPForwardManager(context.Background(), cfg, func(string) (net.PacketConn, error) {
		var err error
		overlay, err = net.ListenPacket("udp", "127.0.0.1:0")
		return overlay, err
	}, nil)
	if err := m.Start(cfg); err != nil {
		t.Fatal(err)
	}
	first, err := net.Dial("udp", overlay.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := net.Dial("udp", overlay.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	_, _ = first.Write([]byte("first"))
	deadline := time.Now().Add(time.Second)
	for m.stats["test-udp"].active.Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if m.stats["test-udp"].active.Load() != 1 {
		t.Fatal("first UDP session not started")
	}
	_, _ = second.Write([]byte("second"))
	deadline = time.Now().Add(time.Second)
	for m.stats["test-udp"].rejected.Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if m.stats["test-udp"].rejected.Load() != 1 {
		t.Fatal("second UDP session was not rejected")
	}
	m.Stop()
	if m.stats["test-udp"].active.Load() != 0 {
		t.Fatal("UDP session leaked after stop")
	}
}

func TestUDPConfigValidation(t *testing.T) {
	cfg := config{UDPForwards: []udpForwardConfig{{Name: "udp", NetbirdPort: 19000, LocalAddress: "127.0.0.1:9000"}}}
	if err := cfg.validateRuntime(); err != nil {
		t.Fatal(err)
	}
	if cfg.UDPForwards[0].MaxSessions != 16 || cfg.UDPForwards[0].idleTimeout != 30*time.Second {
		t.Fatal("UDP defaults incorrect")
	}
	cfg.UDPForwards = append(cfg.UDPForwards, udpForwardConfig{Name: "other", NetbirdPort: 19000, LocalAddress: "127.0.0.1:9001"})
	if err := cfg.validateRuntime(); err == nil {
		t.Fatal("duplicate UDP port accepted")
	}
	cfg.UDPForwards[1].NetbirdPort = 19001
	cfg.UDPForwards[1].LocalAddress = "192.0.2.1:9001"
	if err := cfg.validateRuntime(); err == nil {
		t.Fatal("external LAN forwarding accepted")
	}
}
