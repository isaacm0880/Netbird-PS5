package main

import (
	"fmt"
	"net"
	"strconv"
)

// automaticPortAllowed is evaluated after NetBird's userspace ACL firewall
// and after gVisor has tried exact TCP listeners. It never accepts the
// dashboard or diagnostic port as an automatic service destination.
func automaticPortAllowed(cfg config, port uint16) bool {
	p := int(port)
	if cfg.ForwardMode != "automatic" || p == 0 || p == 19080 || p == cfg.Web.Port || (cfg.Echo.Enabled && p == cfg.Echo.Port) {
		return false
	}
	for _, excluded := range cfg.AutoExcludedPorts {
		if excluded == p {
			return false
		}
	}
	if len(cfg.AutoPortRanges) == 0 {
		return true
	}
	for _, r := range cfg.AutoPortRanges {
		if p >= r.From && p <= r.To {
			return true
		}
	}
	return false
}

// handleAutomatic receives only connections without an exact overlay listener.
// The cache of per-port counters is bounded to avoid unbounded memory growth
// if peers probe many ports. Each connection is still governed by the global
// and per-port limits in handleAccepted.
func (m *forwardManager) handleAutomatic(conn net.Conn, port uint16) {
	cfg := m.autoConfig.Load()
	if cfg == nil || !automaticPortAllowed(*cfg, port) || m.ctx.Err() != nil {
		_ = conn.Close()
		return
	}
	m.mu.Lock()
	live := m.autoLive[int(port)]
	if live == nil {
		if len(m.autoLive) >= 256 {
			for previousPort, previous := range m.autoLive {
				if previous.active.Load() == 0 && previous.pending.Load() == 0 {
					delete(m.autoLive, previousPort)
					delete(m.stats, fmt.Sprintf("auto-%d", previousPort))
					break
				}
			}
			if len(m.autoLive) >= 256 {
				m.mu.Unlock()
				_ = conn.Close()
				return
			}
		}
		live = &liveListener{}
		m.autoLive[int(port)] = live
	}
	live.pending.Add(1)
	name := fmt.Sprintf("auto-%d", port)
	stats := m.stats[name]
	if stats == nil {
		stats = &forwardCounters{}
		m.stats[name] = stats
	}
	m.mu.Unlock()
	defer live.pending.Add(-1)
	limit := 8
	if limit > cfg.GlobalConnectionLimit {
		limit = cfg.GlobalConnectionLimit
	}
	spec := listenerSpec{name: name, port: int(port), target: net.JoinHostPort(cfg.AutoLocalIP, strconv.Itoa(int(port))), limit: limit, idle: cfg.runtime.idleTimeout, counters: stats}
	// The netstack callback runs on a packet delivery path. Keep dialing and
	// proxy I/O off that path; the forwarder itself bounds pending handshakes.
	m.handleAccepted(conn, spec, live)
}
