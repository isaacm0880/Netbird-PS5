package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"net"
	"net/netip"
)

func startLANDashboard(ctx context.Context, cfg config, hub *dashboardHub, ip netip.Addr, dir string) (*webService, error) {
	if !cfg.Web.LanEnabled {
		return nil, nil
	}
	certificate, fingerprint, err := localTLSCert(dir, ip)
	if err != nil {
		return nil, fmt.Errorf("local dashboard TLS: %w", err)
	}
	requests := make(chan webRequest)
	go hub.serve(ctx, requests)
	lanCfg := cfg
	lanCfg.Web.Enabled = true
	listen := func(_ string) (net.Listener, error) {
		base, err := net.Listen("tcp", net.JoinHostPort(ip.String(), fmt.Sprint(cfg.Web.Port)))
		if err != nil {
			return nil, err
		}
		return tls.NewListener(base, &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{certificate}}), nil
	}
	server, err := startWeb(ctx, lanCfg, listen, requests, dir+"/web-token")
	if err != nil {
		return nil, err
	}
	log.Printf("LAN dashboard ready: https://%s:%d certificate_sha256=%s", ip, cfg.Web.Port, fingerprint)
	if cfg.SetupPending {
		code, err := newPairingCode()
		if err != nil {
			log.Printf("setup pairing unavailable: %v", err)
		}
		notifyBestEffort(cfg.notificationsEnabled(), "setup_ready", fmt.Sprintf("NetBird PS5 — Setup required\nOpen: https://%s:%d", ip, cfg.Web.Port))
		if code != "" {
			notifyBestEffort(cfg.notificationsEnabled(), "setup_pairing_code", "NetBird dashboard pairing code:\n"+code)
		}
		notifyBestEffort(cfg.notificationsEnabled(), "setup_code_location", "Recovery access code: /data/netbird/web-token")
		notifyBestEffort(cfg.notificationsEnabled(), "setup_tls_fingerprint", "Dashboard TLS SHA-256: "+fingerprint)
	}
	return server, nil
}
