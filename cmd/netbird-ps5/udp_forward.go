package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type udpCounters struct {
	active       atomic.Int64
	sessions     atomic.Uint64
	rejected     atomic.Uint64
	bytesToLocal atomic.Uint64
	bytesToPeer  atomic.Uint64
}

type udpSession struct {
	peer    net.Addr
	local   *net.UDPConn
	last    atomic.Int64
	toLocal atomic.Uint64
	toPeer  atomic.Uint64
}

type udpRule struct {
	config   udpForwardConfig
	overlay  net.PacketConn
	mu       sync.Mutex
	writeMu  sync.Mutex
	sessions map[string]*udpSession
	stats    *udpCounters
}

type udpForwardManager struct {
	ctx          context.Context
	cancel       context.CancelFunc
	listen       func(string) (net.PacketConn, error)
	global       chan struct{}
	rules        []*udpRule
	stats        map[string]*udpCounters
	autoConfig   *atomic.Pointer[config]
	autoMu       sync.Mutex
	autoSessions map[net.Conn]struct{}
	autoPorts    map[int]int
	autoStats    map[int]*udpCounters
	wg           sync.WaitGroup
}

func newUDPForwardManager(parent context.Context, cfg config, listen func(string) (net.PacketConn, error), previous map[string]*udpCounters) *udpForwardManager {
	ctx, cancel := context.WithCancel(parent)
	if previous == nil {
		previous = make(map[string]*udpCounters)
	}
	return &udpForwardManager{ctx: ctx, cancel: cancel, listen: listen, global: make(chan struct{}, cfg.GlobalUDPSessionLimit), stats: previous, autoSessions: make(map[net.Conn]struct{}), autoPorts: make(map[int]int), autoStats: make(map[int]*udpCounters)}
}

func (m *udpForwardManager) Start(cfg config) error {
	if cfg.ForwardMode == "disabled" || (cfg.ForwardMode == "automatic" && !cfg.ManualOverrides) {
		return nil
	}
	for _, f := range cfg.UDPForwards {
		pc, err := m.listen(net.JoinHostPort("", strconv.Itoa(f.NetbirdPort)))
		if err != nil {
			m.Stop()
			return fmt.Errorf("listen on NetBird UDP port %d: %w", f.NetbirdPort, err)
		}
		stats := m.stats[f.Name]
		if stats == nil {
			stats = &udpCounters{}
			m.stats[f.Name] = stats
		}
		rule := &udpRule{config: f, overlay: pc, sessions: make(map[string]*udpSession), stats: stats}
		m.rules = append(m.rules, rule)
		log.Printf("overlay UDP listener started: name=%s port=%d max_sessions=%d idle_timeout=%s", f.Name, f.NetbirdPort, f.MaxSessions, f.idleTimeout)
		m.wg.Add(1)
		go m.readLoop(rule)
	}
	return nil
}

func (m *udpForwardManager) readLoop(rule *udpRule) {
	defer m.wg.Done()
	buf := make([]byte, 65535)
	for {
		n, peer, err := rule.overlay.ReadFrom(buf)
		if err != nil {
			if m.ctx.Err() == nil {
				log.Printf("overlay UDP listener %s stopped: %v", rule.config.Name, err)
			}
			return
		}
		if n == 0 || peer == nil || m.ctx.Err() != nil {
			continue
		}
		session := m.sessionFor(rule, peer)
		if session == nil {
			continue
		}
		session.last.Store(time.Now().UnixNano())
		_ = session.local.SetWriteDeadline(time.Now().Add(2 * time.Second))
		written, err := session.local.Write(buf[:n])
		if written > 0 {
			rule.stats.bytesToLocal.Add(uint64(written))
			session.toLocal.Add(uint64(written))
		}
		if err != nil || written != n {
			log.Printf("UDP forward %s remote=%s: local write failed bytes=%d/%d error=%v", rule.config.Name, peer, written, n, err)
			_ = session.local.Close()
		}
	}
}

func (m *udpForwardManager) sessionFor(rule *udpRule, peer net.Addr) *udpSession {
	key := peer.String()
	rule.mu.Lock()
	defer rule.mu.Unlock()
	if m.ctx.Err() != nil {
		return nil
	}
	if session := rule.sessions[key]; session != nil {
		return session
	}
	if len(rule.sessions) >= rule.config.MaxSessions {
		m.reject(rule, "per_port_limit")
		return nil
	}
	select {
	case m.global <- struct{}{}:
	default:
		m.reject(rule, "global_limit")
		return nil
	}
	address, err := net.ResolveUDPAddr("udp", rule.config.LocalAddress)
	if err != nil {
		<-m.global
		log.Printf("UDP forward %s: invalid local address: %v", rule.config.Name, err)
		return nil
	}
	local, err := net.DialUDP("udp", nil, address)
	if err != nil {
		<-m.global
		log.Printf("UDP forward %s: local dial failed: %v", rule.config.Name, err)
		return nil
	}
	session := &udpSession{peer: peer, local: local}
	session.last.Store(time.Now().UnixNano())
	rule.sessions[key] = session
	rule.stats.active.Add(1)
	id := rule.stats.sessions.Add(1)
	log.Printf("UDP session started: name=%s id=%d remote=%s active=%d", rule.config.Name, id, key, rule.stats.active.Load())
	m.wg.Add(1)
	go m.replyLoop(rule, key, session, id)
	return session
}

func (m *udpForwardManager) reject(rule *udpRule, reason string) {
	n := rule.stats.rejected.Add(1)
	if n == 1 || n%16 == 0 {
		log.Printf("UDP session rejected: name=%s reason=%s active=%d limit=%d rejected=%d", rule.config.Name, reason, rule.stats.active.Load(), rule.config.MaxSessions, n)
	}
}

func (m *udpForwardManager) replyLoop(rule *udpRule, key string, session *udpSession, id uint64) {
	defer m.wg.Done()
	defer func() {
		_ = session.local.Close()
		rule.mu.Lock()
		if rule.sessions[key] == session {
			delete(rule.sessions, key)
		}
		rule.mu.Unlock()
		rule.stats.active.Add(-1)
		<-m.global
		log.Printf("UDP session finished: name=%s id=%d bytes_to_local=%d bytes_to_peer=%d", rule.config.Name, id, session.toLocal.Load(), session.toPeer.Load())
	}()
	buf := make([]byte, 65535)
	checkInterval := rule.config.idleTimeout
	if checkInterval <= 0 || checkInterval > time.Second {
		checkInterval = time.Second
	}
	for m.ctx.Err() == nil {
		_ = session.local.SetReadDeadline(time.Now().Add(checkInterval))
		n, err := session.local.Read(buf)
		if n > 0 {
			rule.writeMu.Lock()
			_ = rule.overlay.SetWriteDeadline(time.Now().Add(2 * time.Second))
			written, writeErr := rule.overlay.WriteTo(buf[:n], session.peer)
			rule.writeMu.Unlock()
			if written > 0 {
				rule.stats.bytesToPeer.Add(uint64(written))
				session.toPeer.Add(uint64(written))
				session.last.Store(time.Now().UnixNano())
			}
			if writeErr != nil || written != n {
				log.Printf("UDP forward %s id=%d: overlay write failed bytes=%d/%d error=%v", rule.config.Name, id, written, n, writeErr)
				return
			}
		}
		if err == nil {
			continue
		}
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			if time.Since(time.Unix(0, session.last.Load())) >= rule.config.idleTimeout {
				return
			}
			continue
		}
		if m.ctx.Err() == nil {
			log.Printf("UDP forward %s id=%d: local read stopped: %v", rule.config.Name, id, err)
		}
		return
	}
}

func (m *udpForwardManager) Stop() {
	m.cancel()
	m.autoMu.Lock()
	for conn := range m.autoSessions {
		_ = conn.Close()
	}
	m.autoMu.Unlock()
	for _, rule := range m.rules {
		_ = rule.overlay.Close()
		rule.mu.Lock()
		for _, session := range rule.sessions {
			_ = session.local.Close()
		}
		rule.mu.Unlock()
	}
	m.wg.Wait()
}
