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
	toLocal   atomic.Uint64
	toPeer    atomic.Uint64
	lastIO    atomic.Int64
	lastRead  atomic.Int64
	lastWrite atomic.Int64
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
			log.Printf("connection progress: name=%s id=%d bytes_to_local=%d bytes_to_peer=%d since_last_io=%s since_last_read=%s since_last_write=%s",
				name, id, p.toLocal.Load(), p.toPeer.Load(), time.Since(time.Unix(0, p.lastIO.Load())).Round(time.Second),
				time.Since(time.Unix(0, p.lastRead.Load())).Round(time.Second), time.Since(time.Unix(0, p.lastWrite.Load())).Round(time.Second))
		}
	}
}

type listenerSpec struct {
	name     string
	port     int
	target   string
	limit    int
	echo     bool
	idle     time.Duration
	counters *forwardCounters
}

type liveListener struct {
	listener net.Listener
	spec     atomic.Pointer[listenerSpec]
	active   atomic.Int64
	pending  atomic.Int64
	retired  atomic.Bool
}

type forwardManager struct {
	ctx            context.Context
	cancel         context.CancelFunc
	config         config
	runtime        runtimeOptions
	listen         func(string) (net.Listener, error)
	global         chan struct{}
	mu             sync.Mutex
	listeners      map[int]*liveListener
	connections    map[net.Conn]struct{}
	stats          map[string]*forwardCounters
	autoLive       map[int]*liveListener
	autoConfig     atomic.Pointer[config]
	wg             sync.WaitGroup
	inboundAllowed bool
}

func newForwardManager(parent context.Context, cfg config, listen func(string) (net.Listener, error)) *forwardManager {
	ctx, cancel := context.WithCancel(parent)
	m := &forwardManager{ctx: ctx, cancel: cancel, config: cfg, runtime: cfg.runtime, listen: listen, global: make(chan struct{}, cfg.GlobalConnectionLimit), listeners: make(map[int]*liveListener), autoLive: make(map[int]*liveListener), connections: make(map[net.Conn]struct{}), stats: make(map[string]*forwardCounters), inboundAllowed: serviceInbound(cfg)}
	m.autoConfig.Store(&cfg)
	return m
}

func (m *forwardManager) specs(cfg config) []listenerSpec {
	var specs []listenerSpec
	if cfg.ForwardMode != "disabled" && (cfg.ForwardMode == "" || cfg.ForwardMode == "manual" || cfg.ManualOverrides) {
		for _, f := range cfg.TCPForwards {
			stats := m.stats[f.Name]
			if stats == nil {
				stats = &forwardCounters{}
			}
			idle := f.idleTimeout
			if idle == 0 {
				idle = m.runtime.idleTimeout
			}
			specs = append(specs, listenerSpec{name: f.Name, port: f.NetbirdPort, target: f.LocalAddress, limit: f.MaxConnections, idle: idle, counters: stats})
		}
	}
	if cfg.Echo.Enabled && cfg.ForwardMode != "disabled" {
		stats := m.stats["echo"]
		if stats == nil {
			stats = &forwardCounters{}
		}
		specs = append(specs, listenerSpec{name: "echo", port: cfg.Echo.Port, limit: cfg.Echo.MaxConnections, echo: true, idle: m.runtime.idleTimeout, counters: stats})
	}
	return specs
}

func (m *forwardManager) Start() error {
	specs := m.specs(m.config)
	for _, spec := range specs {
		listener, err := m.listen(net.JoinHostPort("", strconv.Itoa(spec.port)))
		if err != nil {
			m.Stop()
			return fmt.Errorf("listen on NetBird port %d: %w", spec.port, err)
		}
		live := &liveListener{listener: listener}
		copySpec := spec
		live.spec.Store(&copySpec)
		m.listeners[spec.port] = live
		m.stats[spec.name] = spec.counters
		log.Printf("overlay listener started: name=%s port=%d echo=%t", spec.name, spec.port, spec.echo)
		m.wg.Add(1)
		go m.accept(live)
	}
	return nil
}

// ReloadForwarding binds all new ports before changing any live listener.
// Connections already accepted keep their original destination and limits.
func (m *forwardManager) ReloadForwarding(next config) error {
	if m.ctx.Err() != nil {
		return m.ctx.Err()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	specs := m.specs(next)
	if !m.inboundAllowed && (len(specs) != 0 || next.ForwardMode == "automatic") {
		return fmt.Errorf("enabling inbound traffic requires a full service restart")
	}
	wanted := make(map[int]listenerSpec, len(specs))
	opened := make(map[int]*liveListener)
	for _, spec := range specs {
		wanted[spec.port] = spec
		if _, exists := m.listeners[spec.port]; exists {
			continue
		}
		listener, err := m.listen(net.JoinHostPort("", strconv.Itoa(spec.port)))
		if err != nil {
			for _, live := range opened {
				_ = live.listener.Close()
			}
			return fmt.Errorf("reload listen on NetBird port %d: %w", spec.port, err)
		}
		live := &liveListener{listener: listener}
		copySpec := spec
		live.spec.Store(&copySpec)
		opened[spec.port] = live
	}
	for port, live := range m.listeners {
		if _, keep := wanted[port]; !keep {
			live.retired.Store(true)
			_ = live.listener.Close()
			delete(m.listeners, port)
			log.Printf("overlay listener removed: port=%d", port)
		}
	}
	for _, spec := range specs {
		copySpec := spec
		if live, exists := m.listeners[spec.port]; exists {
			live.spec.Store(&copySpec)
		} else {
			live := opened[spec.port]
			m.listeners[spec.port] = live
			m.wg.Add(1)
			go m.accept(live)
			log.Printf("overlay listener added: name=%s port=%d", spec.name, spec.port)
		}
		m.stats[spec.name] = spec.counters
	}
	m.config = next
	m.autoConfig.Store(&next)
	return nil
}

func (m *forwardManager) accept(live *liveListener) {
	defer m.wg.Done()
	for {
		conn, err := live.listener.Accept()
		if err != nil {
			if m.ctx.Err() == nil {
				log.Printf("overlay listener %s: %v", live.spec.Load().name, err)
			}
			return
		}
		if live.retired.Load() || m.ctx.Err() != nil {
			_ = conn.Close()
			continue
		}
		spec := *live.spec.Load()
		m.handleAccepted(conn, spec, live)
	}
}

func (m *forwardManager) handleAccepted(conn net.Conn, spec listenerSpec, live *liveListener) {
	select {
	case m.global <- struct{}{}:
	default:
		if rejected := spec.counters.rejected.Add(1); rejected == 1 || rejected%16 == 0 {
			log.Printf("connection rejected: name=%s port=%d reason=global_limit active=%d limit=%d rejected=%d", spec.name, spec.port, len(m.global), cap(m.global), rejected)
		}
		conn.Close()
		return
	}
	if live.active.Add(1) > int64(spec.limit) {
		live.active.Add(-1)
		<-m.global
		if rejected := spec.counters.rejected.Add(1); rejected == 1 || rejected%16 == 0 {
			log.Printf("connection rejected: name=%s port=%d reason=per_port_limit active=%d limit=%d rejected=%d", spec.name, spec.port, live.active.Load(), spec.limit, rejected)
		}
		conn.Close()
		return
	}
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		live.active.Add(-1)
		<-m.global
		conn.Close()
		return
	}
	m.connections[conn] = struct{}{}
	m.wg.Add(1)
	m.mu.Unlock()
	spec.counters.active.Add(1)
	id := spec.counters.connections.Add(1)
	go func() {
		defer m.wg.Done()
		progress := &connectionProgress{}
		progress.activity()
		progress.lastRead.Store(progress.lastIO.Load())
		progress.lastWrite.Store(progress.lastIO.Load())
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
			live.active.Add(-1)
			<-m.global
		}()
		if spec.echo {
			m.echo(conn, spec.counters, progress, id)
			return
		}
		m.proxy(conn, spec, progress, id)
	}()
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
	ctx, cancel := context.WithTimeout(m.ctx, m.runtime.connectTimeout)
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
		done <- copyHalf(local, peer, spec.idle, &spec.counters.bytesToLocal, &progress.toLocal, progress)
	}()
	go func() {
		done <- copyHalf(peer, local, spec.idle, &spec.counters.bytesToPeer, &progress.toPeer, progress)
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
			progress.lastRead.Store(time.Now().UnixNano())
			remaining := buf[:n]
			for len(remaining) > 0 {
				_ = dst.SetWriteDeadline(time.Now().Add(idle))
				written, writeErr := dst.Write(remaining)
				count.Add(uint64(written))
				individual.Add(uint64(written))
				if written > 0 {
					progress.activity()
					progress.lastWrite.Store(time.Now().UnixNano())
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
		_ = conn.SetReadDeadline(time.Now().Add(m.runtime.idleTimeout))
		n, err := conn.Read(buf)
		if n > 0 {
			counters.bytesToLocal.Add(uint64(n))
			progress.toLocal.Add(uint64(n))
			progress.activity()
			progress.lastRead.Store(time.Now().UnixNano())
			remaining := buf[:n]
			for len(remaining) > 0 {
				_ = conn.SetWriteDeadline(time.Now().Add(m.runtime.idleTimeout))
				written, writeErr := conn.Write(remaining)
				counters.bytesToPeer.Add(uint64(written))
				progress.toPeer.Add(uint64(written))
				if written > 0 {
					progress.activity()
					progress.lastWrite.Store(time.Now().UnixNano())
				}
				remaining = remaining[written:]
				if writeErr != nil {
					log.Printf("echo id=%d: write stopped: %v bytes_read=%d bytes_written=%d attempted=%d remaining=%d", id, writeErr, progress.toLocal.Load(), progress.toPeer.Load(), n, len(remaining))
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
	for _, live := range m.listeners {
		_ = live.listener.Close()
	}
	for conn := range m.connections {
		_ = conn.Close()
	}
	m.mu.Unlock()
	m.wg.Wait()
}
