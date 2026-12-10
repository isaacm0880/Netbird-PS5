package main

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/netbirdio/netbird/client/embed"
	"golang.org/x/sys/unix"
)

// lineRedactor keeps each log line together so a setup key is removed even
// when an upstream logger splits one line across several writes.
type lineRedactor struct {
	mu      sync.Mutex
	dst     io.Writer
	secret  string
	pending string
}

var startupSecret atomic.Value // string; read by startup and service goroutines
var savedSender *os.File
var startupNotificationsEnabled = true

func (w *lineRedactor) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending += string(p)
	for {
		i := strings.IndexByte(w.pending, '\n')
		if i < 0 {
			break
		}
		line := w.redact(w.pending[:i+1])
		if _, err := io.WriteString(w.dst, line); err != nil {
			return 0, err
		}
		w.pending = w.pending[i+1:]
	}
	return len(p), nil
}
func (w *lineRedactor) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pending != "" {
		_, _ = io.WriteString(w.dst, w.redact(w.pending))
		w.pending = ""
	}
}

func (w *lineRedactor) redact(value string) string {
	if w.secret == "" {
		return value
	}
	return strings.ReplaceAll(value, w.secret, "[REDACTED]")
}

func (w *lineRedactor) SetSecret(secret string) {
	w.mu.Lock()
	w.secret = secret
	w.mu.Unlock()
}

func main() {
	if err := run(); err != nil {
		var errno syscall.Errno
		if errors.As(err, &errno) {
			startupReport("failure: %v (errno=%d)", err, errno)
		} else {
			startupReport("failure: %v", err)
		}
		startupReport("exit: pid=%d code=1", os.Getpid())
		startupReport("lock lifecycle: process exit releases native lock fd=%s", os.Getenv("PS5_LOCK_FD"))
		notifyBestEffort(startupNotificationsEnabled, "startup_failure", "NetBird failed to start\nCheck /data/netbird/launcher.log")
		os.Exit(1)
	}
	startupReport("exit: pid=%d code=0", os.Getpid())
	startupReport("lock lifecycle: process exit releases native lock fd=%s", os.Getenv("PS5_LOCK_FD"))
}

// stderr is captured by the native launcher before Go starts. The saved
// sender descriptor is separate from stdout/stderr so EPIPE cannot kill Go.
func startupReport(format string, args ...any) {
	elapsed := ""
	if start, err := strconv.ParseInt(os.Getenv("PS5_LAUNCH_MONO_NS"), 10, 64); err == nil && start > 0 {
		var now unix.Timespec
		if unix.ClockGettime(unix.CLOCK_MONOTONIC, &now) == nil {
			elapsed = fmt.Sprintf(" elapsed_ms=%d", (now.Sec*1e9+now.Nsec-start)/1e6)
		}
	}
	line := fmt.Sprintf("netbird-ps5: %s pid=%d%s %s\n", time.Now().UTC().Format(time.RFC3339Nano), os.Getpid(), elapsed, fmt.Sprintf(format, args...))
	if secret, ok := startupSecret.Load().(string); ok && secret != "" {
		line = strings.ReplaceAll(line, secret, "[REDACTED]")
	}
	_, _ = os.Stderr.WriteString(line)
	if fd, err := strconv.Atoi(os.Getenv("PS5_SENDER_FD")); err == nil && fd >= 3 {
		_, _ = syscall.Write(fd, []byte(line))
	}
}

func senderWriter() *os.File {
	fd, err := strconv.Atoi(os.Getenv("PS5_SENDER_FD"))
	if err != nil || fd < 3 {
		return nil
	}
	savedSender = os.NewFile(uintptr(fd), "payload-sender")
	return savedSender
}

func closeSender() {
	if fd, err := strconv.Atoi(os.Getenv("PS5_SENDER_FD")); err == nil && fd >= 3 {
		startupReport("sender detach: shutting down write side fd=%d", fd)
		// SHUT_WR sends FIN even when the ELF loader still holds another
		// descriptor for this socket. Closing our duplicate alone cannot.
		if err := shutdownSender(fd); err != nil {
			startupReport("sender detach: shutdown fd=%d failed: %v", fd, err)
		}
		if savedSender != nil {
			if err := savedSender.Close(); err != nil {
				startupReport("sender detach: close fd=%d failed: %v", fd, err)
			}
		} else {
			if err := syscall.Close(fd); err != nil {
				startupReport("sender detach: close fd=%d failed: %v", fd, err)
			}
		}
		_ = os.Unsetenv("PS5_SENDER_FD")
	}
	// PS5 has returned EPERM when closing fd 0. SHUT_WR on the saved sender
	// socket already delivers EOF; leave loader-owned stdin untouched.
	startupReport("sender detach: stdin fd=0 retained")
}

func shutdownSender(fd int) error { return syscall.Shutdown(fd, syscall.SHUT_WR) }

func run() (runErr error) {
	startupReport("stage=data_directory begin")
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	startupReport("stage=data_directory complete")
	if fd, err := strconv.Atoi(os.Getenv("PS5_LOCK_FD")); err == nil && fd >= 3 {
		var st syscall.Stat_t
		if err := syscall.Fstat(fd, &st); err != nil {
			return fmt.Errorf("native lock descriptor fd=%d unavailable: %w", fd, err)
		}
		startupReport("stage=native_lock verified fd=%d", fd)
	}
	startupReport("stage=config_load begin")
	if created, err := ensureDefaultConfig(dataDir + "/config.json"); err != nil {
		return fmt.Errorf("initialize configuration: %w", err)
	} else if created {
		startupReport("stage=config_created first_install=true")
	}
	cfg, startup, diagnostic, err := loadConfig(dataDir + "/config.json")
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	startupReport("stage=config_load complete mode=%s", cfg.Mode)
	startupSecret.Store(cfg.SetupKey)
	startupNotificationsEnabled = cfg.notificationsEnabled()
	if cfg.Notifications == nil {
		startupReport("notification configuration: enabled=true source=default")
	} else {
		startupReport("notification configuration: enabled=%t source=config", cfg.notificationsEnabled())
	}
	startupReport("stage=log_open begin")
	f, err := openRotatingLog(dataDir+"/netbird-ps5.log", cfg.LogMaxBytes, cfg.LogBackups)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	startupReport("stage=log_open complete")
	defer f.Close()
	var sender io.Writer = senderWriter()
	startupReport("stage=logging_initialize begin sender_attached=%t", sender != nil)
	redactor := &lineRedactor{dst: bestEffortTee{file: f, sender: sender}, secret: cfg.SetupKey}
	defer redactor.Flush()
	log.SetOutput(redactor)
	log.SetFlags(log.LstdFlags | log.LUTC)
	startupReport("stage=logging_initialize complete")
	log.Printf("Go %s %s/%s initialized; pid=%d GOMAXPROCS=%d", runtime.Version(), runtime.GOOS, runtime.GOARCH, os.Getpid(), runtime.GOMAXPROCS(0))
	defer func() {
		if runErr != nil {
			log.Printf("NetBird failure: %v", runErr)
		}
	}()
	log.Printf("configuration loaded: pid=%d mode=%s management=%s hostname=%s log_level=%s startup=%s diagnostic=%s", os.Getpid(), cfg.Mode, cfg.ManagementURL, cfg.Hostname, cfg.LogLevel, startup, diagnostic)
	log.Printf("startup stage: verifying TLS roots")
	startupReport("stage=tls_roots begin")
	if err := provisionCABundle(caPath); err != nil {
		return fmt.Errorf("provision TLS roots: %w", err)
	}
	if err := os.Setenv("SSL_CERT_FILE", caPath); err != nil {
		return fmt.Errorf("set TLS certificate path: %w", err)
	}
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		return fmt.Errorf("read TLS certificate bundle: %w", err)
	}
	verifiedBundle := x509.NewCertPool()
	if !verifiedBundle.AppendCertsFromPEM(caPEM) {
		return fmt.Errorf("TLS certificate bundle %s contains no usable certificates", caPath)
	}
	roots, err := x509.SystemCertPool()
	if err != nil || roots == nil || len(roots.Subjects()) == 0 {
		return fmt.Errorf("load TLS certificates from %s: %v", caPath, err)
	}
	log.Printf("TLS certificate pool loaded from %s (%d subjects)", caPath, len(roots.Subjects()))
	startupReport("stage=tls_roots complete subjects=%d", len(roots.Subjects()))
	if err := os.Setenv("NB_USE_NETSTACK_MODE", "true"); err != nil {
		return err
	}
	if err := os.Setenv("NB_DISABLE_NAT_MAPPER", "true"); err != nil {
		return err
	}
	log.Printf("userspace WireGuard/netstack selected; kernel TUN, host routes, and NAT mapping disabled")
	if cfg.Mode == "service" {
		ctx, stopSignal := context.WithCancel(context.Background())
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
		defer func() { signal.Stop(signals); stopSignal() }()
		go func() {
			select {
			case sig := <-signals:
				startupReport("signal: received=%s; cancelling service and reconnect loops", sig)
				stopSignal()
			case <-ctx.Done():
			}
		}()
		reloads := make(chan os.Signal, 1)
		signal.Notify(reloads, syscall.SIGHUP)
		defer signal.Stop(reloads)
		return runManaged(ctx, cfg, startup, redactor, reloads)
	}
	var privateKey string
	if cfg.SetupKey == "" {
		privateKey, err = existingPrivateKey(dataDir + "/peer.json")
		if err != nil {
			return fmt.Errorf("read existing peer identity: %w", err)
		}
		log.Printf("startup stage: reusing stored peer identity")
	} else {
		log.Printf("startup stage: stored identity will be reused if present")
	}

	log.Printf("startup stage: initializing embedded client")
	startupReport("stage=embed_new begin")
	client, err := embed.New(embed.Options{
		DeviceName: cfg.Hostname, SetupKey: cfg.SetupKey, PrivateKey: privateKey, ManagementURL: cfg.ManagementURL,
		ConfigPath: dataDir + "/peer.json", StatePath: dataDir + "/state.json",
		LogLevel: cfg.LogLevel, LogOutput: redactor,
		DisableClientRoutes: true, BlockInbound: !serviceInbound(cfg), BlockLANAccess: true,
		DisableSSHServer: true,
	})
	if err != nil {
		return fmt.Errorf("initialize embedded client: %w", err)
	}
	log.Printf("embedded client initialized; identity and state paths configured")
	startupReport("stage=embed_new complete")
	startupReport("stage=signal_setup begin")
	ctx, stopSignal := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer func() { signal.Stop(signals); stopSignal() }()
	go func() {
		select {
		case sig := <-signals:
			startupReport("signal: received=%s; cancelling service and reconnect loops", sig)
			stopSignal()
		case <-ctx.Done():
		}
	}()
	startupReport("stage=signal_setup complete")
	return runDiagnostic(ctx, client, cfg, startup, diagnostic)
}

func runDiagnostic(ctx context.Context, client *embed.Client, cfg config, startup, diagnostic time.Duration) error {
	startCtx, cancelStart := context.WithTimeout(ctx, startup)
	log.Printf("startup stage: connecting and authenticating to management")
	err := client.Start(startCtx)
	cancelStart()
	disarmWatchdog()
	if err != nil {
		return fmt.Errorf("start embedded client: %w", err)
	}
	log.Printf("management authentication completed; userspace WireGuard/netstack engine started")
	defer func() { _ = stopClient(client) }()
	manager := newForwardManager(ctx, cfg, client.ListenTCP)
	if err := manager.Start(); err != nil {
		return err
	}
	defer manager.Stop()
	udp := newUDPForwardManager(ctx, cfg, client.ListenUDP, nil)
	if err := udp.Start(cfg); err != nil {
		return err
	}
	defer udp.Stop()
	testCtx, stopTests := context.WithCancel(ctx)
	var testWG sync.WaitGroup
	var testActive atomic.Bool
	defer func() { stopTests(); testWG.Wait() }()
	log.Printf("checking management, signalling, relay and peer status")
	timer := time.NewTimer(diagnostic)
	defer timer.Stop()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	established := false
	connectedNotificationSent := false
	var lastOutbound time.Time
	for {
		connected, err := reportStatus(client)
		if err != nil {
			log.Printf("status error: %v", err)
		}
		established = connected
		if connected && !connectedNotificationSent {
			connectedNotificationSent = notifyConnected(cfg.notificationsEnabled(), client.SnapshotStatus().LocalPeerState.IP)
		}
		if cfg.OutboundTest.Enabled && time.Since(lastOutbound) >= cfg.runtime.outboundInterval && testActive.CompareAndSwap(false, true) {
			lastOutbound = time.Now()
			testWG.Add(1)
			go func() {
				defer testWG.Done()
				defer testActive.Store(false)
				runConfiguredOutbound(testCtx, client, cfg)
			}()
		}
		select {
		case <-ctx.Done():
			log.Printf("shutdown requested: %v", ctx.Err())
			return nil
		case <-timer.C:
			if !established {
				return errors.New("management and signalling connection with assigned IP was not confirmed during diagnostic session")
			}
			log.Printf("diagnostic session completed; connection was confirmed")
			return nil
		case <-ticker.C:
		}
	}
}

func reportStatus(client *embed.Client) (bool, error) {
	status, err := client.Status()
	if err != nil {
		return false, err
	}
	log.Printf("status: management=%t signalling=%t assigned_ip=%s peers=%d relays=%d",
		status.ManagementState.Connected, status.SignalState.Connected, status.LocalPeerState.IP, len(status.Peers), len(status.Relays))
	if status.ManagementState.Error != nil {
		log.Printf("management error: %v", status.ManagementState.Error)
	}
	if status.SignalState.Error != nil {
		log.Printf("signalling error: %v", status.SignalState.Error)
	}
	connectedPeers := 0
	for _, peer := range status.Peers {
		connected := peer.ConnStatus == embed.PeerStatusConnected
		if connected {
			connectedPeers++
		}
		log.Printf("peer: name=%s ip=%s connected=%t relayed=%t", peer.FQDN, peer.IP, connected, peer.Relayed)
	}
	log.Printf("peer summary: connected=%d discovered=%d", connectedPeers, len(status.Peers))
	for _, relay := range status.Relays {
		log.Printf("relay probe: transport=%s ok=%t error=%v", relay.Transport, relay.Err == nil, relay.Err)
	}
	return status.ManagementState.Connected && status.SignalState.Connected && status.LocalPeerState.IP != "", nil
}
