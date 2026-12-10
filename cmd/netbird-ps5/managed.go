package main

import (
	"context"
	"fmt"
	"log"
	"net/netip"
	"os"
	"time"

	"github.com/netbirdio/netbird/client/embed"
)

func newManagedClient(cfg config, redactor *lineRedactor) (*embed.Client, error) {
	var privateKey string
	if cfg.SetupKey == "" {
		key, err := existingPrivateKey(dataDir + "/peer.json")
		if err != nil {
			return nil, fmt.Errorf("stored peer identity unavailable: %w", err)
		}
		privateKey = key
		log.Printf("startup stage: reusing stored peer identity")
	}
	return embed.New(embed.Options{
		DeviceName: cfg.Hostname, SetupKey: cfg.SetupKey, PrivateKey: privateKey, ManagementURL: cfg.ManagementURL,
		ConfigPath: dataDir + "/peer.json", StatePath: dataDir + "/state.json", LogLevel: cfg.LogLevel, LogOutput: redactor,
		DisableClientRoutes: true, BlockInbound: !serviceInbound(cfg),
		BlockLANAccess: true, DisableSSHServer: true,
	})
}

func managedControl(action string, cfg *config, hub *dashboardHub) bool {
	if action == "disconnect" {
		return true
	}
	if action != "identity_reset" {
		return false
	}
	next, suffix, err := resetRegisteredIdentity(dataDir, *cfg)
	if err != nil {
		log.Printf("identity reset failed: %v", err)
		hub.setPhase("identity_reset_failed", err.Error())
		return true
	}
	*cfg = next
	hub.updateConfig(next)
	hub.setPhase("setup_required", "")
	code, err := newPairingCode()
	if err != nil {
		log.Printf("new pairing code after identity reset unavailable: %v", err)
	}
	if code != "" {
		notifyBestEffort(next.notificationsEnabled(), "setup_pairing_code", "NetBird dashboard pairing code:\n"+code)
	}
	log.Printf("identity reset complete: backup_suffix=%s; waiting for new setup key", suffix)
	return false
}

func runManaged(ctx context.Context, cfg config, startup time.Duration, redactor *lineRedactor, reloads <-chan os.Signal) error {
	var hub *dashboardHub
	disconnected := false
	if cfg.Web.LanEnabled {
		ip, err := activeLANIP()
		if err != nil {
			return fmt.Errorf("detect LAN address: %w", err)
		}
		hub = newDashboardHub(cfg, ip, dataDir+"/config.json")
		lan, err := startLANDashboard(ctx, cfg, hub, ip, dataDir)
		if err != nil {
			return fmt.Errorf("start local dashboard: %w", err)
		}
		defer lan.Stop()
		startupReport("stage=lan_dashboard ready url=https://%s:%d", ip, cfg.Web.Port)
		disarmWatchdog()
		closeSender()
	} else {
		hub = newDashboardHub(cfg, netip.Addr{}, dataDir+"/config.json")
	}
	for ctx.Err() == nil {
		if disconnected {
			hub.setPhase("disconnected", "")
			select {
			case cfg = <-hub.enroll:
				disconnected = false
				continue
			case action := <-hub.control:
				disconnected = managedControl(action, &cfg, hub)
				continue
			case <-ctx.Done():
				return nil
			}
		}
		if cfg.SetupPending && cfg.SetupKey == "" {
			if _, err := existingPrivateKey(dataDir + "/peer.json"); err != nil {
				hub.setPhase("setup_required", "")
				select {
				case cfg = <-hub.enroll:
					continue
				case action := <-hub.control:
					disconnected = managedControl(action, &cfg, hub)
					continue
				case <-ctx.Done():
					return nil
				}
			}
		}
		redactor.SetSecret(cfg.SetupKey)
		startupSecret.Store(cfg.SetupKey)
		hub.setPhase("connecting", "")
		client, err := newManagedClient(cfg, redactor)
		if err != nil {
			hub.setPhase("connection_failed", err.Error())
			if cfg.Web.LanEnabled {
				select {
				case cfg = <-hub.enroll:
					continue
				case action := <-hub.control:
					disconnected = managedControl(action, &cfg, hub)
					continue
				case <-ctx.Done():
					return nil
				}
			}
			return err
		}
		attemptCtx, cancel := context.WithCancel(ctx)
		result := make(chan error, 1)
		go func() { result <- runService(attemptCtx, client, cfg, startup, reloads, hub) }()
		select {
		case err = <-result:
			cancel()
			cfg = hub.currentConfig()
			if ctx.Err() != nil {
				return nil
			}
			if err == nil {
				return nil
			}
			log.Printf("connection attempt ended: %v", err)
			hub.setPhase("connection_failed", err.Error())
			if !cfg.Web.LanEnabled {
				return err
			}
			select {
			case cfg = <-hub.enroll:
				continue
			case action := <-hub.control:
				disconnected = managedControl(action, &cfg, hub)
				continue
			case <-ctx.Done():
				return nil
			}
		case next := <-hub.enroll:
			cancel()
			<-result
			cfg = next
			continue
		case action := <-hub.control:
			cancel()
			<-result
			cfg = hub.currentConfig()
			disconnected = managedControl(action, &cfg, hub)
			continue
		case <-ctx.Done():
			cancel()
			<-result
			return nil
		}
	}
	return nil
}
