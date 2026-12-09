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
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/netbirdio/netbird/client/embed"
)

// lineRedactor keeps each log line together so a setup key is removed even
// when an upstream logger splits one line across several writes.
type lineRedactor struct {
	mu      sync.Mutex
	dst     io.Writer
	secret  string
	pending string
}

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

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "netbird-ps5: failed; see /data/netbird/netbird-ps5.log and launcher.log")
		os.Exit(1)
	}
}

func run() (runErr error) {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	cfg, startup, diagnostic, err := loadConfig(dataDir + "/config.json")
	if err != nil {
		fmt.Fprintf(os.Stderr, "configuration error: %v\n", err)
		return err
	}
	f, err := openRotatingLog(dataDir+"/netbird-ps5.log", cfg.LogMaxBytes, cfg.LogBackups)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	defer f.Close()
	var sender io.Writer = os.Stdout
	if cfg.Mode == "service" {
		if err := detachSender(); err != nil {
			return fmt.Errorf("detach service from payload sender: %w", err)
		}
		sender = nil
	}
	redactor := &lineRedactor{dst: bestEffortTee{file: f, sender: sender}, secret: cfg.SetupKey}
	defer redactor.Flush()
	log.SetOutput(redactor)
	log.SetFlags(log.LstdFlags | log.LUTC)
	log.Printf("Go %s %s/%s initialized; pid=%d GOMAXPROCS=%d", runtime.Version(), runtime.GOOS, runtime.GOARCH, os.Getpid(), runtime.GOMAXPROCS(0))
	defer func() {
		if runErr != nil {
			log.Printf("NetBird failure: %v", runErr)
		}
	}()
	log.Printf("configuration loaded: pid=%d mode=%s management=%s hostname=%s log_level=%s startup=%s diagnostic=%s", os.Getpid(), cfg.Mode, cfg.ManagementURL, cfg.Hostname, cfg.LogLevel, startup, diagnostic)
	log.Printf("startup stage: verifying TLS roots")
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
	if err := os.Setenv("NB_USE_NETSTACK_MODE", "true"); err != nil {
		return err
	}
	if err := os.Setenv("NB_DISABLE_NAT_MAPPER", "true"); err != nil {
		return err
	}
	log.Printf("userspace WireGuard/netstack selected; kernel TUN, host routes, and NAT mapping disabled")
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
	client, err := embed.New(embed.Options{
		DeviceName: cfg.Hostname, SetupKey: cfg.SetupKey, PrivateKey: privateKey, ManagementURL: cfg.ManagementURL,
		ConfigPath: dataDir + "/peer.json", StatePath: dataDir + "/state.json",
		LogLevel: cfg.LogLevel, LogOutput: redactor,
		DisableClientRoutes: true, BlockInbound: len(cfg.TCPForwards) == 0 && !cfg.Echo.Enabled, BlockLANAccess: true,
		DisableSSHServer: true,
	})
	if err != nil {
		return fmt.Errorf("initialize embedded client: %w", err)
	}
	log.Printf("embedded client initialized; identity and state paths configured")
	ctx, stopSignal := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignal()
	if cfg.Mode == "service" {
		return runService(ctx, client, cfg, startup)
	}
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
	var lastOutbound time.Time
	for {
		connected, err := reportStatus(client)
		if err != nil {
			log.Printf("status error: %v", err)
		}
		established = connected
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
