package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/netbirdio/netbird/client/embed"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var processStarted = time.Now()

type offlineTracker struct{ since time.Time }

type connectivityNotice struct {
	wasConnected bool
	lostSince    time.Time
	lossShown    bool
}

func (n *connectivityNotice) Observe(connected bool, now time.Time, after time.Duration) (lost, restored bool) {
	if connected {
		restored = n.lossShown
		n.wasConnected = true
		n.lostSince = time.Time{}
		n.lossShown = false
		return false, restored
	}
	if !n.wasConnected || n.lossShown {
		return false, false
	}
	if n.lostSince.IsZero() {
		n.lostSince = now
		return false, false
	}
	if now.Sub(n.lostSince) < after {
		return false, false
	}
	n.lossShown = true
	return true, false
}

func (t *offlineTracker) Observe(connected bool, now time.Time, after time.Duration) bool {
	if connected {
		t.since = time.Time{}
		return false
	}
	if t.since.IsZero() {
		t.since = now
	}
	return now.Sub(t.since) >= after
}

func disarmWatchdog() {
	value := os.Getenv("PS5_WATCHDOG_FD")
	if value == "" {
		return
	}
	fd, err := strconv.Atoi(value)
	if err != nil {
		log.Printf("watchdog descriptor invalid: %v", err)
		return
	}
	if _, err := syscall.Write(fd, []byte{1}); err != nil {
		log.Printf("watchdog disarm failed: %v", err)
		startupReport("watchdog disarm failed fd=%d error=%v", fd, err)
	} else {
		startupReport("watchdog disarmed fd=%d", fd)
	}
	_ = syscall.Close(fd)
	_ = os.Unsetenv("PS5_WATCHDOG_FD")
}

func stopClient(client *embed.Client) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.Stop(ctx); err != nil {
		log.Printf("client shutdown error: %v", err)
		return err
	} else {
		log.Printf("client stopped cleanly")
	}
	return nil
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func nextBackoff(current, max time.Duration) time.Duration {
	if current > max/2 {
		return max
	}
	return current * 2
}

func runService(ctx context.Context, client *embed.Client, cfg config, startup time.Duration, reloads <-chan os.Signal) error {
	log.Printf("persistent service starting: pid=%d", os.Getpid())
	backoff := cfg.runtime.reconnectInitial
	firstAttempt := true
	var starts, restarts uint64
	forwardStats := make(map[string]*forwardCounters)
	udpStats := make(map[string]*udpCounters)
	var mgmConnections, signalConnections uint64
	senderDetached := false
	connectedNotificationSent := false
	engineInboundAllowed := len(cfg.TCPForwards) != 0 || len(cfg.UDPForwards) != 0 || cfg.Echo.Enabled || cfg.Web.Enabled
	var notice connectivityNotice
	defer func() {
		if ctx.Err() != nil && connectedNotificationSent {
			notifyBestEffort(cfg.notificationsEnabled(), "disconnected", "NetBird disconnected")
		}
	}()
	for ctx.Err() == nil {
		startCtx, cancel := context.WithTimeout(ctx, startup)
		log.Printf("service connection attempt=%d timeout=%s", starts+1, startup)
		startupReport("stage=client_start begin attempt=%d timeout=%s", starts+1, startup)
		err := client.Start(startCtx)
		cancel()
		if err != nil {
			startupReport("stage=client_start failed attempt=%d error=%v", starts+1, err)
		} else {
			startupReport("stage=client_start complete attempt=%d", starts+1)
		}
		if firstAttempt {
			disarmWatchdog()
			firstAttempt = false
		}
		starts++
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if permanentAuthError(err) {
				return fmt.Errorf("authentication failed: %w", err)
			}
			log.Printf("service startup failed: %v; retrying in %s", err, backoff)
			if !sleepContext(ctx, backoff) {
				return nil
			}
			backoff = nextBackoff(backoff, cfg.runtime.reconnectMax)
			continue
		}
		if ctx.Err() != nil {
			startupReport("shutdown during startup; stopping client without starting listeners")
			_ = stopClient(client)
			return nil
		}
		backoff = cfg.runtime.reconnectInitial
		manager := newForwardManager(ctx, cfg, client.ListenTCP)
		manager.inboundAllowed = engineInboundAllowed
		manager.stats = forwardStats
		if err := manager.Start(); err != nil {
			if stopErr := stopClient(client); stopErr != nil {
				return fmt.Errorf("start listeners: %v; stop client: %w", err, stopErr)
			}
			return fmt.Errorf("start overlay listeners: %w", err)
		}
		udp := newUDPForwardManager(ctx, cfg, client.ListenUDP, udpStats)
		if err := udp.Start(cfg); err != nil {
			manager.Stop()
			if stopErr := stopClient(client); stopErr != nil {
				return fmt.Errorf("start UDP listeners: %v; stop client: %w", err, stopErr)
			}
			return fmt.Errorf("start UDP listeners: %w", err)
		}
		webRequests := make(chan webRequest)
		webCtx, stopWeb := context.WithCancel(ctx)
		web, err := startWeb(webCtx, cfg, client.ListenTCP, webRequests, dataDir+"/web-token")
		if err != nil {
			stopWeb()
			udp.Stop()
			manager.Stop()
			if stopErr := stopClient(client); stopErr != nil {
				return fmt.Errorf("start web: %v; stop client: %w", err, stopErr)
			}
			return fmt.Errorf("start web interface: %w", err)
		}
		log.Printf("persistent service active: pid=%d starts=%d restarts=%d", os.Getpid(), starts, restarts)
		startupReport("stage=service_active complete starts=%d", starts)
		if !senderDetached {
			closeSender()
			senderDetached = true
		}
		restart := monitorService(ctx, client, manager, udp, web, cfg, processStarted, starts, restarts, &mgmConnections, &signalConnections, &connectedNotificationSent, &notice, reloads, webRequests)
		cfg = manager.config
		stopWeb()
		web.Stop()
		udp.Stop()
		udpStats = udp.stats
		manager.Stop()
		forwardStats = manager.stats
		if err := stopClient(client); err != nil {
			return fmt.Errorf("stop before reconnect: %w", err)
		}
		if !restart || ctx.Err() != nil {
			startupReport("service stopped pid=%d intentional=%t", os.Getpid(), ctx.Err() != nil)
			return nil
		}
		restarts++
		log.Printf("service restarting after prolonged disconnection; backoff=%s", backoff)
		if !sleepContext(ctx, backoff) {
			return nil
		}
		backoff = nextBackoff(backoff, cfg.runtime.reconnectMax)
	}
	return nil
}

func monitorService(ctx context.Context, client *embed.Client, manager *forwardManager, udp *udpForwardManager, web *webService, cfg config, started time.Time, starts, restarts uint64, mgmConnections, signalConnections *uint64, connectedNotificationSent *bool, notice *connectivityNotice, reloads <-chan os.Signal, webRequests <-chan webRequest) bool {
	testCtx, stopTests := context.WithCancel(ctx)
	var testWG sync.WaitGroup
	var testActive atomic.Bool
	defer func() { stopTests(); testWG.Wait() }()
	statusTick := time.NewTicker(10 * time.Second)
	defer statusTick.Stop()
	reloadTick := time.NewTicker(10 * time.Second)
	defer reloadTick.Stop()
	configHash, _ := configFingerprint(dataDir + "/config.json")
	observedHash := configHash
	resourceTick := time.NewTicker(cfg.runtime.resourceInterval)
	defer resourceTick.Stop()
	var outboundTick *time.Ticker
	var outbound <-chan time.Time
	if cfg.OutboundTest.Enabled {
		outboundTick = time.NewTicker(cfg.runtime.outboundInterval)
		outbound = outboundTick.C
		defer outboundTick.Stop()
	}
	var offline offlineTracker
	wasMgm, wasSignal := false, false
	lastNotificationState := ""
	for {
		select {
		case <-ctx.Done():
			log.Printf("service shutdown requested: %v", ctx.Err())
			return false
		case req := <-webRequests:
			result := handleServiceWebRequest(client, manager, udp, web, req, &configHash)
			req.reply <- result
			cfg = manager.config
			observedHash, _ = configFingerprint(dataDir + "/config.json")
		case <-reloads:
			if ctx.Err() != nil {
				return false
			}
			if err := reloadServiceConfig(manager, dataDir+"/config.json", "SIGHUP"); err == nil {
				configHash, _ = configFingerprint(dataDir + "/config.json")
			}
			cfg = manager.config
			observedHash, _ = configFingerprint(dataDir + "/config.json")
		case <-reloadTick.C:
			fingerprint, err := configFingerprint(dataDir + "/config.json")
			if err != nil {
				log.Printf("configuration reload check failed: %v", err)
			} else if fingerprint != observedHash {
				observedHash = fingerprint
				if err := reloadServiceConfig(manager, dataDir+"/config.json", "file change"); err == nil {
					configHash = fingerprint
				}
				cfg = manager.config
			}
		case <-statusTick.C:
			if ctx.Err() != nil {
				return false
			}
			status := client.SnapshotStatus()
			mgm, signal := status.ManagementState.Connected, status.SignalState.Connected
			if lost, restored := notice.Observe(mgm && signal, time.Now(), cfg.runtime.notificationLossAfter); lost {
				log.Printf("connection notification: sustained loss for %s", cfg.runtime.notificationLossAfter)
				notifyBestEffort(cfg.notificationsEnabled(), "connection_lost", "NetBird — Connection lost. Reconnecting...")
			} else if restored {
				log.Printf("connection notification: connectivity restored")
				notifyBestEffort(cfg.notificationsEnabled(), "reconnected", "NetBird — Reconnected")
			}
			if !*connectedNotificationSent {
				state := fmt.Sprintf("management=%t signalling=%t assigned_ip=%s", mgm, signal, status.LocalPeerState.IP)
				if state != lastNotificationState {
					log.Printf("notification: connected eligibility %s", state)
					lastNotificationState = state
				}
			}
			if mgm && !*connectedNotificationSent {
				*connectedNotificationSent = notifyConnected(cfg.notificationsEnabled(), status.LocalPeerState.IP)
			}
			if mgm != wasMgm || signal != wasSignal {
				log.Printf("service connection state: management=%t signalling=%t assigned_ip=%s peers=%d relays=%d", mgm, signal, status.LocalPeerState.IP, len(status.Peers), len(status.Relays))
			}
			if mgm && !wasMgm {
				*mgmConnections++
			}
			if signal && !wasSignal {
				*signalConnections++
			}
			wasMgm, wasSignal = mgm, signal
			if offline.Observe(mgm && signal, time.Now(), cfg.runtime.reconnectAfter) {
				log.Printf("management/signalling unavailable for %s; restarting embedded client", time.Since(offline.since).Round(time.Second))
				return true
			}
		case <-resourceTick.C:
			status := client.SnapshotStatus()
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			connected := 0
			for _, p := range status.Peers {
				if p.ConnStatus == embed.PeerStatusConnected {
					connected++
				}
			}
			var active int64
			var connections, rejected, toLocal, toPeer uint64
			for name, c := range manager.stats {
				a, n, r, bIn, bOut := c.active.Load(), c.connections.Load(), c.rejected.Load(), c.bytesToLocal.Load(), c.bytesToPeer.Load()
				active += a
				connections += n
				rejected += r
				toLocal += bIn
				toPeer += bOut
				log.Printf("forward stats: name=%s active=%d connections=%d rejected=%d bytes_to_local=%d bytes_to_peer=%d", name, a, n, r, bIn, bOut)
			}
			for name, c := range udp.stats {
				log.Printf("UDP forward stats: name=%s active_sessions=%d sessions=%d rejected=%d bytes_to_local=%d bytes_to_peer=%d", name, c.active.Load(), c.sessions.Load(), c.rejected.Load(), c.bytesToLocal.Load(), c.bytesToPeer.Load())
			}
			log.Printf("resource stats: pid=%d uptime=%s go_heap_alloc=%d go_heap_sys=%d go_goroutines=%d active_forward_connections=%d forward_connections=%d rejected_connections=%d bytes_to_local=%d bytes_to_peer=%d connected_peers=%d relays=%d mgm_connections=%d signal_connections=%d starts=%d restarts=%d", os.Getpid(), time.Since(started).Round(time.Second), mem.HeapAlloc, mem.HeapSys, runtime.NumGoroutine(), active, connections, rejected, toLocal, toPeer, connected, len(status.Relays), *mgmConnections, *signalConnections, starts, restarts)
			boundLauncherLog(dataDir+"/launcher.log", 1<<20)
		case <-outbound:
			if testActive.CompareAndSwap(false, true) {
				testWG.Add(1)
				go func() {
					defer testWG.Done()
					defer testActive.Store(false)
					runConfiguredOutbound(testCtx, client, cfg)
				}()
			}
		}
	}
}

func configFingerprint(path string) ([32]byte, error) {
	var zero [32]byte
	f, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil {
		return zero, err
	}
	if len(data) > 1<<20 {
		return zero, fmt.Errorf("configuration exceeds 1 MiB")
	}
	return sha256.Sum256(data), nil
}

func handleServiceWebRequest(client *embed.Client, manager *forwardManager, udp *udpForwardManager, web *webService, req webRequest, configHash *[32]byte) webResponse {
	switch req.action {
	case "status":
		status := client.SnapshotStatus()
		view := webStatusView{PID: os.Getpid(), UptimeSeconds: int64(time.Since(processStarted).Seconds()), ManagementConnected: status.ManagementState.Connected, SignalConnected: status.SignalState.Connected, AssignedIP: status.LocalPeerState.IP, Peers: []webPeerView{}, Forwards: []webCounterView{}}
		if web != nil {
			view.WebConnections = web.limited.active.Load()
		}
		for _, p := range status.Peers {
			view.Peers = append(view.Peers, webPeerView{Name: p.FQDN, IP: p.IP, Connected: p.ConnStatus == embed.PeerStatusConnected, Relayed: p.Relayed})
		}
		for name, c := range manager.stats {
			view.Forwards = append(view.Forwards, webCounterView{Name: name, Protocol: "tcp", Active: c.active.Load(), Connections: c.connections.Load(), Rejected: c.rejected.Load(), BytesToLocal: c.bytesToLocal.Load(), BytesToPeer: c.bytesToPeer.Load()})
		}
		for name, c := range udp.stats {
			view.Forwards = append(view.Forwards, webCounterView{Name: name, Protocol: "udp", Active: c.active.Load(), Connections: c.sessions.Load(), Rejected: c.rejected.Load(), BytesToLocal: c.bytesToLocal.Load(), BytesToPeer: c.bytesToPeer.Load()})
		}
		sort.Slice(view.Peers, func(i, j int) bool { return view.Peers[i].Name < view.Peers[j].Name })
		sort.Slice(view.Forwards, func(i, j int) bool { return view.Forwards[i].Name < view.Forwards[j].Name })
		return webResponse{value: view}
	case "config":
		cfg := manager.config
		return webResponse{value: webRuleView{TCPForwards: cfg.TCPForwards, UDPForwards: cfg.UDPForwards, Echo: cfg.Echo, Notifications: cfg.notificationsEnabled(), NotificationLossAfter: cfg.NotificationLossAfter, WebPort: cfg.Web.Port}}
	case "rules", "notifications":
		next := manager.config
		if req.action == "rules" {
			next.TCPForwards = req.rules
			next.Echo = req.echo
		} else {
			enabled := req.notifications
			next.Notifications = &enabled
			next.NotificationLossAfter = req.lossAfter
		}
		if err := next.validateRuntime(); err != nil {
			return webResponse{err: err}
		}
		if err := reloadableConfig(manager.config, next); err != nil {
			return webResponse{err: err}
		}
		if err := applyWebConfig(manager, next, dataDir+"/config.json", configHash); err != nil {
			return webResponse{err: err}
		}
		return webResponse{value: map[string]bool{"applied": true}}
	default:
		return webResponse{err: fmt.Errorf("unknown web action")}
	}
}

func applyWebConfig(manager *forwardManager, next config, path string, configHash *[32]byte) error {
	currentHash, err := configFingerprint(path)
	if err != nil {
		return err
	}
	if currentHash != *configHash {
		return fmt.Errorf("configuration changed on disk; wait for reload and retry")
	}
	previous, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomicConfig(path, append(data, '\n')); err != nil {
		return err
	}
	if err := reloadServiceConfig(manager, path, "web"); err != nil {
		if rollbackErr := writeAtomicConfig(path, previous); rollbackErr != nil {
			return fmt.Errorf("reload rejected: %v; restore original config failed: %w", err, rollbackErr)
		}
		*configHash, _ = configFingerprint(path)
		return err
	}
	*configHash, _ = configFingerprint(path)
	return nil
}

func writeAtomicConfig(path string, data []byte) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("configuration file must be regular and owner-only")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".config-web-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func reloadServiceConfig(manager *forwardManager, path, reason string) error {
	log.Printf("configuration reload requested: pid=%d reason=%s", os.Getpid(), reason)
	next, _, _, err := loadConfig(path)
	if err == nil {
		err = reloadableConfig(manager.config, next)
	}
	if err == nil {
		err = manager.ReloadForwarding(next)
	}
	if err != nil {
		log.Printf("configuration reload rejected: %v", err)
		return err
	}
	log.Printf("configuration reload applied: forwards=%d echo=%t", len(next.TCPForwards), next.Echo.Enabled)
	return nil
}

func permanentAuthError(err error) bool {
	code := status.Code(err)
	return code == codes.PermissionDenied || code == codes.Unauthenticated || code == codes.InvalidArgument
}

func runConfiguredOutbound(ctx context.Context, client *embed.Client, cfg config) {
	host, _, err := net.SplitHostPort(cfg.OutboundTest.Address)
	if err != nil {
		return
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return
	}
	_, _, known := client.IdentityForIP(ip)
	if !known {
		log.Printf("outbound test skipped: destination is not a discovered NetBird peer")
		return
	}
	latency, bytes, err := outboundEchoTest(ctx, cfg, client.Dial)
	if err != nil {
		log.Printf("outbound test failed: bytes_sent=%d error=%v", bytes, err)
		return
	}
	log.Printf("outbound test passed: connect_latency=%s verified_round_trip_bytes=%d", latency, bytes)
}

func boundLauncherLog(path string, max int64) {
	st, err := os.Stat(path)
	if err != nil || st.Size() <= max {
		return
	}
	if err := os.Truncate(path, 0); err != nil {
		log.Printf("launcher log truncation failed: %v", err)
	} else {
		log.Printf("launcher log reached %d bytes and was truncated", max)
	}
}
