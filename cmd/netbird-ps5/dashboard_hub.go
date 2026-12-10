package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type dashboardHub struct {
	mu         sync.RWMutex
	cfg        config
	lanIP      netip.Addr
	phase      string
	errText    string
	service    chan webRequest
	serviceCtx context.Context
	enroll     chan config
	control    chan string
	configPath string
}

func newDashboardHub(cfg config, ip netip.Addr, path string) *dashboardHub {
	phase := "connecting"
	if cfg.SetupPending && cfg.SetupKey == "" {
		phase = "setup_required"
	}
	return &dashboardHub{cfg: cfg, lanIP: ip, phase: phase, enroll: make(chan config, 1), control: make(chan string, 1), configPath: path}
}

func (h *dashboardHub) setPhase(phase, reason string) {
	h.mu.Lock()
	h.phase = phase
	h.errText = reason
	if h.cfg.SetupKey != "" {
		h.errText = strings.ReplaceAll(reason, h.cfg.SetupKey, "[REDACTED]")
	}
	h.mu.Unlock()
}
func (h *dashboardHub) setService(ch chan webRequest, ctx context.Context) {
	h.mu.Lock()
	h.service = ch
	h.serviceCtx = ctx
	h.phase = "connected"
	h.errText = ""
	h.mu.Unlock()
}
func (h *dashboardHub) clearService(cfg config) {
	h.mu.Lock()
	h.service = nil
	h.serviceCtx = nil
	h.cfg = cfg
	h.phase = "reconnecting"
	h.mu.Unlock()
}
func (h *dashboardHub) updateConfig(cfg config) {
	h.mu.Lock()
	h.cfg = cfg
	h.mu.Unlock()
}

func (h *dashboardHub) currentConfig() config {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return cloneConfig(h.cfg)
}

func (h *dashboardHub) serve(ctx context.Context, requests <-chan webRequest) {
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-requests:
			h.mu.RLock()
			service, serviceCtx := h.service, h.serviceCtx
			h.mu.RUnlock()
			if service != nil && req.action != "setup" {
				select {
				case service <- req:
					continue
				case <-serviceCtx.Done():
				case <-ctx.Done():
					return
				}
			}
			req.reply <- h.handle(req)
		}
	}
}

func (h *dashboardHub) handle(req webRequest) webResponse {
	h.mu.RLock()
	cfg, phase, reason, ip := cloneConfig(h.cfg), h.phase, h.errText, h.lanIP
	h.mu.RUnlock()
	switch req.action {
	case "status":
		lan := ""
		if ip.IsValid() {
			lan = ip.String()
		}
		return webResponse{value: webStatusView{PID: os.Getpid(), UptimeSeconds: int64(time.Since(processStarted).Seconds()), Phase: phase, Error: reason, LANIP: lan, Hostname: cfg.Hostname, ForwardMode: cfg.ForwardMode, Peers: []webPeerView{}, Forwards: []webCounterView{}}}
	case "config":
		return webResponse{value: configView(cfg)}
	case "setup":
		if !cfg.SetupPending {
			return webResponse{err: fmt.Errorf("already registered; identity reset requires explicit confirmation")}
		}
		input := req.setup
		input.Hostname = strings.TrimSpace(input.Hostname)
		if input.Hostname == "" {
			input.Hostname = "PS5"
		}
		if len(input.Hostname) > 63 || strings.ContainsAny(input.Hostname, "\r\n\t") {
			return webResponse{err: fmt.Errorf("hostname must be at most 63 characters without controls")}
		}
		input.SetupKey = strings.TrimSpace(input.SetupKey)
		if input.SetupKey == "" || len(input.SetupKey) > 512 || strings.ContainsAny(input.SetupKey, "\r\n\t ") {
			return webResponse{err: fmt.Errorf("enter a valid setup key")}
		}
		if input.ManagementURL == "" {
			input.ManagementURL = "https://api.netbird.io:443"
		}
		u, err := url.Parse(input.ManagementURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return webResponse{err: fmt.Errorf("management server must be an HTTPS URL without credentials")}
		}
		if input.ForwardMode != "" && input.ForwardMode != "automatic" && input.ForwardMode != "manual" && input.ForwardMode != "disabled" {
			return webResponse{err: fmt.Errorf("invalid forwarding mode")}
		}
		cfg.Hostname = input.Hostname
		cfg.ManagementURL = input.ManagementURL
		cfg.SetupKey = input.SetupKey
		if input.ForwardMode != "" {
			cfg.ForwardMode = input.ForwardMode
		}
		if err := cfg.validateRuntime(); err != nil {
			return webResponse{err: err}
		}
		if err := writeConfigWithoutLogging(h.configPath, cfg); err != nil {
			return webResponse{err: err}
		}
		h.mu.Lock()
		h.cfg = cfg
		h.phase = "registering"
		h.errText = ""
		h.mu.Unlock()
		h.queue(cfg)
		return webResponse{value: map[string]bool{"accepted": true}}
	case "rules", "notifications", "forwarding":
		switch req.action {
		case "rules":
			cfg.TCPForwards, cfg.Echo = req.rules, req.echo
		case "notifications":
			enabled := req.notifications
			cfg.Notifications, cfg.NotificationLossAfter = &enabled, req.lossAfter
		case "forwarding":
			cfg.ForwardMode, cfg.ManualOverrides = req.forwardMode, req.manualOverrides
			cfg.AutoExcludedPorts, cfg.AutoPortRanges, cfg.AutoLocalIP = req.autoExcludedPorts, req.autoPortRanges, req.autoLocalIP
		}
		if err := cfg.validateRuntime(); err != nil {
			return webResponse{err: err}
		}
		if err := writeConfigWithoutLogging(h.configPath, cfg); err != nil {
			return webResponse{err: err}
		}
		h.updateConfig(cfg)
		h.queue(cfg)
		return webResponse{value: map[string]bool{"applied": true}}
	case "web_settings":
		if !req.webSettings.Enabled && !req.webSettings.LanEnabled {
			return webResponse{err: fmt.Errorf("at least one dashboard access method must remain enabled")}
		}
		if cfg.SetupPending && !req.webSettings.LanEnabled {
			return webResponse{err: fmt.Errorf("LAN dashboard is required during first-time setup")}
		}
		cfg.Web = req.webSettings
		if err := cfg.validateRuntime(); err != nil {
			return webResponse{err: err}
		}
		if err := writeConfigWithoutLogging(h.configPath, cfg); err != nil {
			return webResponse{err: err}
		}
		h.updateConfig(cfg)
		return webResponse{value: map[string]bool{"restart_required": true}}
	case "advanced":
		req.advanced.apply(&cfg)
		if err := validateAdvancedConfig(&cfg); err != nil {
			return webResponse{err: err}
		}
		if err := writeConfigWithoutLogging(h.configPath, cfg); err != nil {
			return webResponse{err: err}
		}
		h.updateConfig(cfg)
		return webResponse{value: map[string]bool{"restart_required": true}}
	case "udp_rules":
		cfg.UDPForwards = req.udpRules
		if err := cfg.validateRuntime(); err != nil {
			return webResponse{err: err}
		}
		if err := writeConfigWithoutLogging(h.configPath, cfg); err != nil {
			return webResponse{err: err}
		}
		h.updateConfig(cfg)
		return webResponse{value: map[string]bool{"restart_required": true}}
	case "connection":
		if req.control != "connect" && req.control != "disconnect" && req.control != "reconnect" {
			return webResponse{err: fmt.Errorf("invalid connection action")}
		}
		if req.control != "disconnect" && cfg.SetupPending && cfg.SetupKey == "" {
			return webResponse{err: fmt.Errorf("enter a setup key before connecting")}
		}
		select {
		case h.control <- req.control:
		default:
			select {
			case <-h.control:
			default:
			}
			h.control <- req.control
		}
		return webResponse{value: map[string]bool{"accepted": true}}
	case "identity_reset":
		if req.confirmation != "RESET PEER IDENTITY" {
			return webResponse{err: fmt.Errorf("type RESET PEER IDENTITY to confirm")}
		}
		if cfg.SetupPending {
			return webResponse{err: fmt.Errorf("no registered identity to reset")}
		}
		if !cfg.Web.LanEnabled {
			return webResponse{err: fmt.Errorf("enable the LAN dashboard before resetting identity")}
		}
		select {
		case h.control <- "identity_reset":
		default:
			select {
			case <-h.control:
			default:
			}
			h.control <- "identity_reset"
		}
		return webResponse{value: map[string]bool{"accepted": true}}
	default:
		return webResponse{err: fmt.Errorf("service is not connected")}
	}
}

func (h *dashboardHub) queue(cfg config) {
	select {
	case h.enroll <- cfg:
	default:
		select {
		case <-h.enroll:
		default:
		}
		h.enroll <- cfg
	}
}

func writeConfigWithoutLogging(path string, cfg config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicConfig(path, append(data, '\n'))
}
