package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type forwardCounters struct {
	active       atomic.Int64
	connections  atomic.Uint64
	rejected     atomic.Uint64
	bytesToLocal atomic.Uint64
	bytesToPeer  atomic.Uint64
}

type listenerSpec struct {
	name     string
	port     int
	target   string
	limit    int
	echo     bool
	counters *forwardCounters
}

type forwardManager struct {
	ctx         context.Context
	cancel      context.CancelFunc
	config      config
	listen      func(string) (net.Listener, error)
	global      chan struct{}
	mu          sync.Mutex
	listeners   []net.Listener
	connections map[net.Conn]struct{}
	stats       map[string]*forwardCounters
	wg          sync.WaitGroup
}

func newForwardManager(parent context.Context, cfg config, listen func(string) (net.Listener, error)) *forwardManager {
	ctx, cancel := context.WithCancel(parent)
	return &forwardManager{ctx: ctx, cancel: cancel, config: cfg, listen: listen, global: make(chan struct{}, cfg.GlobalConnectionLimit), connections: make(map[net.Conn]struct{}), stats: make(map[string]*forwardCounters)}
}

func (m *forwardManager) Start() error {
	var specs []listenerSpec
	for _, f := range m.config.TCPForwards {
		stats := m.stats[f.Name]
		if stats == nil {
			stats = &forwardCounters{}
		}
		m.stats[f.Name] = stats
		specs = append(specs, listenerSpec{name: f.Name, port: f.NetbirdPort, target: f.LocalAddress, limit: f.MaxConnections, counters: stats})
	}
	if m.config.Echo.Enabled {
		stats := m.stats["echo"]
		if stats == nil {
			stats = &forwardCounters{}
		}
		m.stats["echo"] = stats
		specs = append(specs, listenerSpec{name: "echo", port: m.config.Echo.Port, limit: m.config.Echo.MaxConnections, echo: true, counters: stats})
	}
	for _, spec := range specs {
		listener, err := m.listen(net.JoinHostPort("", strconv.Itoa(spec.port)))
		if err != nil {
			m.Stop()
			return fmt.Errorf("listen on NetBird port %d: %w", spec.port, err)
		}
		m.listeners = append(m.listeners, listener)
		log.Printf("overlay listener started: name=%s port=%d echo=%t", spec.name, spec.port, spec.echo)
		m.wg.Add(1)
		go m.accept(listener, spec)
	}
	return nil
}

func (m *forwardManager) accept(listener net.Listener, spec listenerSpec) {
	defer m.wg.Done()
	local := make(chan struct{}, spec.limit)
	for {
		conn, err := listener.Accept()
		if err != nil {
			if m.ctx.Err() == nil {
				log.Printf("overlay listener %s: %v", spec.name, err)
			}
			return
		}
		select {
		case m.global <- struct{}{}:
		default:
			spec.counters.rejected.Add(1)
			conn.Close()
			continue
		}
		select {
		case local <- struct{}{}:
		default:
			<-m.global
			spec.counters.rejected.Add(1)
			conn.Close()
			continue
		}
		m.mu.Lock()
		if m.ctx.Err() != nil {
			m.mu.Unlock()
			<-local
			<-m.global
			conn.Close()
			return
		}
		m.connections[conn] = struct{}{}
		m.mu.Unlock()
		spec.counters.active.Add(1)
		spec.counters.connections.Add(1)
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer func() {
				conn.Close()
				m.mu.Lock()
				delete(m.connections, conn)
				m.mu.Unlock()
				spec.counters.active.Add(-1)
				<-local
				<-m.global
			}()
			if spec.echo {
				m.echo(conn, spec.counters)
				return
			}
			m.proxy(conn, spec)
		}()
	}
}

func (m *forwardManager) track(conn net.Conn) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return false
	}
	m.connections[conn] = struct{}{}
	return true
}

func (m *forwardManager) proxy(peer net.Conn, spec listenerSpec) {
	ctx, cancel := context.WithTimeout(m.ctx, m.config.runtime.connectTimeout)
	defer cancel()
	local, err := (&net.Dialer{}).DialContext(ctx, "tcp", spec.target)
	if err != nil {
		log.Printf("forward %s: local service unavailable: %v", spec.name, err)
		return
	}
	if !m.track(local) {
		local.Close()
		return
	}
	defer func() { local.Close(); m.mu.Lock(); delete(m.connections, local); m.mu.Unlock() }()
	log.Printf("forward %s: connected peer=%s local=%s", spec.name, peer.RemoteAddr(), spec.target)
	done := make(chan struct{}, 2)
	go func() {
		copyHalf(local, peer, m.config.runtime.idleTimeout, &spec.counters.bytesToLocal)
		done <- struct{}{}
	}()
	go func() {
		copyHalf(peer, local, m.config.runtime.idleTimeout, &spec.counters.bytesToPeer)
		done <- struct{}{}
	}()
	<-done
	<-done
	log.Printf("forward %s: connection closed", spec.name)
}

func copyHalf(dst, src net.Conn, idle time.Duration, count *atomic.Uint64) {
	defer func() {
		if half, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		}
	}()
	buf := make([]byte, 32<<10)
	for {
		_ = src.SetReadDeadline(time.Now().Add(idle))
		n, err := src.Read(buf)
		if n > 0 {
			_ = dst.SetWriteDeadline(time.Now().Add(idle))
			remaining := buf[:n]
			for len(remaining) > 0 {
				written, writeErr := dst.Write(remaining)
				count.Add(uint64(written))
				remaining = remaining[written:]
				if writeErr != nil || written == 0 {
					return
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (m *forwardManager) echo(conn net.Conn, counters *forwardCounters) {
	buf := make([]byte, 32<<10)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(m.config.runtime.idleTimeout))
		n, err := conn.Read(buf)
		if n > 0 {
			counters.bytesToLocal.Add(uint64(n))
			_ = conn.SetWriteDeadline(time.Now().Add(m.config.runtime.idleTimeout))
			written, writeErr := bytes.NewReader(buf[:n]).WriteTo(conn)
			counters.bytesToPeer.Add(uint64(written))
			if writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (m *forwardManager) Stop() {
	m.cancel()
	m.mu.Lock()
	for _, listener := range m.listeners {
		_ = listener.Close()
	}
	for conn := range m.connections {
		_ = conn.Close()
	}
	m.mu.Unlock()
	m.wg.Wait()
}
