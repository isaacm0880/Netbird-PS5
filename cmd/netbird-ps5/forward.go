package main

import (
	"context"
	"fmt"
	"io"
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

type connectionProgress struct {
	toLocal atomic.Uint64
	toPeer  atomic.Uint64
	lastIO  atomic.Int64
}

func (p *connectionProgress) activity() { p.lastIO.Store(time.Now().UnixNano()) }

func watchConnection(done <-chan struct{}, name string, id uint64, p *connectionProgress) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
			log.Printf("connection progress: name=%s id=%d bytes_to_local=%d bytes_to_peer=%d since_last_io=%s",
				name, id, p.toLocal.Load(), p.toPeer.Load(), time.Since(time.Unix(0, p.lastIO.Load())).Round(time.Second))
		}
	}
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
		id := spec.counters.connections.Add(1)
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			progress := &connectionProgress{}
			progress.activity()
			watchDone := make(chan struct{})
			watchExited := make(chan struct{})
			go func() { defer close(watchExited); watchConnection(watchDone, spec.name, id, progress) }()
			started := time.Now()
			log.Printf("connection started: name=%s id=%d peer=%s", spec.name, id, conn.RemoteAddr())
			defer func() {
				close(watchDone)
				<-watchExited
				log.Printf("connection finished: name=%s id=%d duration=%s bytes_to_local=%d bytes_to_peer=%d", spec.name, id,
					time.Since(started).Round(time.Millisecond), progress.toLocal.Load(), progress.toPeer.Load())
				conn.Close()
				m.mu.Lock()
				delete(m.connections, conn)
				m.mu.Unlock()
				spec.counters.active.Add(-1)
				<-local
				<-m.global
			}()
			if spec.echo {
				m.echo(conn, spec.counters, progress, id)
				return
			}
			m.proxy(conn, spec, progress, id)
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

func (m *forwardManager) proxy(peer net.Conn, spec listenerSpec, progress *connectionProgress, id uint64) {
	ctx, cancel := context.WithTimeout(m.ctx, m.config.runtime.connectTimeout)
	defer cancel()
	local, err := (&net.Dialer{}).DialContext(ctx, "tcp", spec.target)
	if err != nil {
		log.Printf("forward %s id=%d: local service unavailable: %v", spec.name, id, err)
		return
	}
	if !m.track(local) {
		local.Close()
		return
	}
	defer func() { local.Close(); m.mu.Lock(); delete(m.connections, local); m.mu.Unlock() }()
	log.Printf("forward %s id=%d: connected local=%s", spec.name, id, spec.target)
	done := make(chan error, 2)
	go func() {
		done <- copyHalf(local, peer, m.config.runtime.idleTimeout, &spec.counters.bytesToLocal, &progress.toLocal, progress)
	}()
	go func() {
		done <- copyHalf(peer, local, m.config.runtime.idleTimeout, &spec.counters.bytesToPeer, &progress.toPeer, progress)
	}()
	first := <-done
	if first != nil {
		_ = peer.Close()
		_ = local.Close()
	}
	second := <-done
	if first != nil || second != nil {
		log.Printf("forward %s id=%d: transfer stopped first=%v second=%v", spec.name, id, first, second)
	}
}

func copyHalf(dst, src net.Conn, idle time.Duration, count, individual *atomic.Uint64, progress *connectionProgress) error {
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
			progress.activity()
			remaining := buf[:n]
			for len(remaining) > 0 {
				_ = dst.SetWriteDeadline(time.Now().Add(idle))
				written, writeErr := dst.Write(remaining)
				count.Add(uint64(written))
				individual.Add(uint64(written))
				if written > 0 {
					progress.activity()
				}
				remaining = remaining[written:]
				if writeErr != nil {
					return writeErr
				}
				if written == 0 {
					return io.ErrShortWrite
				}
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (m *forwardManager) echo(conn net.Conn, counters *forwardCounters, progress *connectionProgress, id uint64) {
	buf := make([]byte, 32<<10)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(m.config.runtime.idleTimeout))
		n, err := conn.Read(buf)
		if n > 0 {
			counters.bytesToLocal.Add(uint64(n))
			progress.toLocal.Add(uint64(n))
			progress.activity()
			remaining := buf[:n]
			for len(remaining) > 0 {
				_ = conn.SetWriteDeadline(time.Now().Add(m.config.runtime.idleTimeout))
				written, writeErr := conn.Write(remaining)
				counters.bytesToPeer.Add(uint64(written))
				progress.toPeer.Add(uint64(written))
				if written > 0 {
					progress.activity()
				}
				remaining = remaining[written:]
				if writeErr != nil {
					log.Printf("echo id=%d: write stopped: %v", id, writeErr)
					return
				}
				if written == 0 {
					log.Printf("echo id=%d: write stopped: %v", id, io.ErrShortWrite)
					return
				}
			}
		}
		if err == io.EOF {
			log.Printf("echo id=%d: peer half-closed", id)
			return
		}
		if err != nil {
			log.Printf("echo id=%d: read stopped: %v", id, err)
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
