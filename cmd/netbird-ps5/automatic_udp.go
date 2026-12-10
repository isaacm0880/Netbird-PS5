package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"sync/atomic"
	"time"
)

// The netstack gives each unmatched UDP 4-tuple a connected endpoint. Keep
// local UDP sockets per flow so replies return to the correct overlay peer.
func (m *udpForwardManager) handleAutomatic(conn net.Conn, port uint16) {
	if m.autoConfig == nil {
		_ = conn.Close()
		return
	}
	cfg := m.autoConfig.Load()
	if cfg == nil || !automaticPortAllowed(*cfg, port) || m.ctx.Err() != nil {
		_ = conn.Close()
		return
	}
	select {
	case m.global <- struct{}{}:
	default:
		_ = conn.Close()
		return
	}
	m.autoMu.Lock()
	limit := 16
	if limit > cfg.GlobalUDPSessionLimit {
		limit = cfg.GlobalUDPSessionLimit
	}
	if m.ctx.Err() != nil || m.autoPorts[int(port)] >= limit {
		m.autoMu.Unlock()
		<-m.global
		_ = conn.Close()
		return
	}
	stats := m.autoStats[int(port)]
	if stats == nil {
		if len(m.autoStats) >= 256 {
			for previousPort, previous := range m.autoStats {
				if previous.active.Load() == 0 && m.autoPorts[previousPort] == 0 {
					delete(m.autoStats, previousPort)
					delete(m.autoPorts, previousPort)
					break
				}
			}
			if len(m.autoStats) >= 256 {
				m.autoMu.Unlock()
				<-m.global
				_ = conn.Close()
				return
			}
		}
		stats = &udpCounters{}
		m.autoStats[int(port)] = stats
	}
	m.autoPorts[int(port)]++
	m.autoSessions[conn] = struct{}{}
	stats.active.Add(1)
	id := stats.sessions.Add(1)
	m.wg.Add(1)
	m.autoMu.Unlock()
	go m.proxyAutomatic(conn, int(port), *cfg, stats, id)
}

func (m *udpForwardManager) proxyAutomatic(peer net.Conn, port int, cfg config, stats *udpCounters, id uint64) {
	defer m.wg.Done()
	defer func() {
		_ = peer.Close()
		m.autoMu.Lock()
		delete(m.autoSessions, peer)
		m.autoPorts[port]--
		m.autoMu.Unlock()
		stats.active.Add(-1)
		<-m.global
	}()
	target := net.JoinHostPort(cfg.AutoLocalIP, strconv.Itoa(port))
	local, err := net.DialTimeout("udp", target, cfg.runtime.connectTimeout)
	if err != nil {
		log.Printf("automatic UDP port=%d session=%d local destination unavailable: %v", port, id, err)
		return
	}
	defer local.Close()
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	done := make(chan error, 2)
	copyPackets := func(dst, src net.Conn, counter *udpCounters, toLocal bool) {
		buffer := make([]byte, 65535)
		for {
			_ = src.SetReadDeadline(time.Now().Add(time.Second))
			n, readErr := src.Read(buffer)
			if n > 0 {
				_ = dst.SetWriteDeadline(time.Now().Add(2 * time.Second))
				written, writeErr := dst.Write(buffer[:n])
				if toLocal {
					counter.bytesToLocal.Add(uint64(written))
				} else {
					counter.bytesToPeer.Add(uint64(written))
				}
				last.Store(time.Now().UnixNano())
				if writeErr != nil {
					done <- writeErr
					return
				}
				if written != n {
					done <- io.ErrShortWrite
					return
				}
			}
			if readErr != nil {
				var timeout net.Error
				if errors.As(readErr, &timeout) && timeout.Timeout() {
					if time.Since(time.Unix(0, last.Load())) < cfg.runtime.idleTimeout && m.ctx.Err() == nil {
						continue
					}
				}
				done <- readErr
				return
			}
		}
	}
	go copyPackets(local, peer, stats, true)
	go copyPackets(peer, local, stats, false)
	first := <-done
	_ = peer.Close()
	_ = local.Close()
	second := <-done
	log.Printf("automatic UDP session finished: port=%d id=%d first=%v second=%v", port, id, first, second)
}

func (m *udpForwardManager) automaticViews() []webCounterView {
	m.autoMu.Lock()
	defer m.autoMu.Unlock()
	views := make([]webCounterView, 0, len(m.autoStats))
	for port, c := range m.autoStats {
		views = append(views, webCounterView{Name: fmt.Sprintf("auto-%d", port), Protocol: "udp", Active: c.active.Load(), Connections: c.sessions.Load(), Rejected: c.rejected.Load(), BytesToLocal: c.bytesToLocal.Load(), BytesToPeer: c.bytesToPeer.Load()})
	}
	return views
}
