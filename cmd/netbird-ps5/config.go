package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const dataDir = "/data/netbird"
const caPath = dataDir + "/ca-certificates.crt"

type config struct {
	SetupPending          bool               `json:"setup_pending"`
	ForwardMode           string             `json:"forward_mode"`
	ManualOverrides       bool               `json:"manual_overrides"`
	AutoExcludedPorts     []int              `json:"auto_excluded_ports"`
	AutoPortRanges        []portRange        `json:"auto_port_ranges"`
	AutoLocalIP           string             `json:"auto_local_ip"`
	ManagementURL         string             `json:"management_url"`
	SetupKey              string             `json:"setup_key"`
	Hostname              string             `json:"hostname"`
	LogLevel              string             `json:"log_level"`
	Mode                  string             `json:"mode"`
	Notifications         *bool              `json:"notifications"`
	NotificationLossAfter string             `json:"notification_loss_after"`
	StartupTimeout        string             `json:"startup_timeout"`
	DiagnosticDuration    string             `json:"diagnostic_duration"`
	TCPForwards           []forwardConfig    `json:"tcp_forwards"`
	UDPForwards           []udpForwardConfig `json:"udp_forwards"`
	GlobalUDPSessionLimit int                `json:"global_udp_session_limit"`
	Web                   webConfig          `json:"web"`
	Echo                  echoConfig         `json:"echo"`
	OutboundTest          outboundTestConfig `json:"outbound_test"`
	GlobalConnectionLimit int                `json:"global_connection_limit"`
	ConnectTimeout        string             `json:"connect_timeout"`
	IdleTimeout           string             `json:"idle_timeout"`
	ReconnectInitial      string             `json:"reconnect_initial"`
	ReconnectMax          string             `json:"reconnect_max"`
	ReconnectAfter        string             `json:"reconnect_after"`
	ResourceInterval      string             `json:"resource_interval"`
	LogMaxBytes           int64              `json:"log_max_bytes"`
	LogBackups            int                `json:"log_backups"`
	runtime               runtimeOptions
}

func (cfg config) notificationsEnabled() bool { return cfg.Notifications == nil || *cfg.Notifications }

func validateAdvancedConfig(cfg *config) error {
	if len(cfg.Hostname) == 0 || len(cfg.Hostname) > 63 || strings.ContainsAny(cfg.Hostname, "\r\n\t") {
		return errors.New("hostname must be 1..63 characters without controls")
	}
	u, err := url.Parse(cfg.ManagementURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("management server must be an HTTPS URL without credentials")
	}
	switch cfg.LogLevel {
	case "trace", "debug", "info", "warn", "error":
	default:
		return errors.New("log_level must be trace, debug, info, warn or error")
	}
	return cfg.validateRuntime()
}

func serviceInbound(cfg config) bool {
	if cfg.Web.Enabled {
		return true
	}
	if cfg.ForwardMode == "automatic" {
		return true
	}
	if cfg.ForwardMode == "disabled" {
		return false
	}
	return len(cfg.TCPForwards) > 0 || len(cfg.UDPForwards) > 0 || cfg.Echo.Enabled
}

func cloneConfig(cfg config) config {
	cfg.TCPForwards = append([]forwardConfig(nil), cfg.TCPForwards...)
	cfg.UDPForwards = append([]udpForwardConfig(nil), cfg.UDPForwards...)
	cfg.AutoExcludedPorts = append([]int(nil), cfg.AutoExcludedPorts...)
	cfg.AutoPortRanges = append([]portRange(nil), cfg.AutoPortRanges...)
	if cfg.Notifications != nil {
		enabled := *cfg.Notifications
		cfg.Notifications = &enabled
	}
	return cfg
}

// TCP listeners and Go notification settings can change while the engine runs.
// Identity, logging, reconnect policy and resource limits require a restart.
func reloadableConfig(current, next config) error {
	udpActive := func(c config) bool {
		return c.ForwardMode != "disabled" && (c.ForwardMode != "automatic" || c.ManualOverrides)
	}
	if len(current.UDPForwards) > 0 && udpActive(current) != udpActive(next) {
		return errors.New("changing UDP manual listener activation requires a full service restart")
	}
	current.TCPForwards, next.TCPForwards = nil, nil
	current.ForwardMode, next.ForwardMode = "", ""
	current.ManualOverrides, next.ManualOverrides = false, false
	current.AutoExcludedPorts, next.AutoExcludedPorts = nil, nil
	current.AutoPortRanges, next.AutoPortRanges = nil, nil
	current.AutoLocalIP, next.AutoLocalIP = "", ""
	current.Echo, next.Echo = echoConfig{}, echoConfig{}
	current.Notifications, next.Notifications = nil, nil
	current.NotificationLossAfter, next.NotificationLossAfter = "", ""
	current.runtime.notificationLossAfter, next.runtime.notificationLossAfter = 0, 0
	if !reflect.DeepEqual(current, next) {
		return errors.New("configuration change requires a full service restart; only tcp_forwards, echo and notification settings can be reloaded")
	}
	return nil
}

type forwardConfig struct {
	Name           string `json:"name"`
	NetbirdPort    int    `json:"netbird_port"`
	LocalAddress   string `json:"local_address"`
	MaxConnections int    `json:"max_connections"`
	IdleTimeout    string `json:"idle_timeout"`
	idleTimeout    time.Duration
}

type portRange struct {
	From int `json:"from"`
	To   int `json:"to"`
}

type echoConfig struct {
	Enabled        bool `json:"enabled"`
	Port           int  `json:"port"`
	MaxConnections int  `json:"max_connections"`
}

type udpForwardConfig struct {
	Name         string `json:"name"`
	NetbirdPort  int    `json:"netbird_port"`
	LocalAddress string `json:"local_address"`
	MaxSessions  int    `json:"max_sessions"`
	IdleTimeout  string `json:"idle_timeout"`
	idleTimeout  time.Duration
}

type webConfig struct {
	Enabled    bool `json:"enabled"`
	LanEnabled bool `json:"lan_enabled"`
	Port       int  `json:"port"`
}

type outboundTestConfig struct {
	Enabled  bool   `json:"enabled"`
	Address  string `json:"address"`
	Bytes    int    `json:"bytes"`
	Interval string `json:"interval"`
}

type runtimeOptions struct {
	connectTimeout, idleTimeout                    time.Duration
	reconnectInitial, reconnectMax, reconnectAfter time.Duration
	notificationLossAfter                          time.Duration
	resourceInterval, outboundInterval             time.Duration
}

func loadConfig(path string) (config, time.Duration, time.Duration, error) {
	var cfg config
	f, err := os.Open(path)
	if err != nil {
		return cfg, 0, 0, fmt.Errorf("open configuration: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return cfg, 0, 0, fmt.Errorf("stat configuration: %w", err)
	}
	if info.Mode().Perm()&0077 != 0 {
		return cfg, 0, 0, errors.New("configuration must not be readable by group or others (chmod 600)")
	}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, 0, 0, fmt.Errorf("decode configuration: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return cfg, 0, 0, errors.New("configuration contains multiple JSON values")
	} else if !errors.Is(err, io.EOF) {
		return cfg, 0, 0, fmt.Errorf("trailing configuration data: %w", err)
	}
	if cfg.ManagementURL == "" {
		cfg.ManagementURL = "https://api.netbird.io:443"
	}
	u, err := url.Parse(cfg.ManagementURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return cfg, 0, 0, errors.New("management_url must be an HTTPS URL without credentials or query")
	}
	if cfg.SetupKey == "REPLACE_WITH_YOUR_SETUP_KEY" {
		cfg.SetupKey = ""
	}
	if strings.TrimSpace(cfg.SetupKey) == "" {
		cfg.SetupKey = ""
		if _, err := existingPrivateKey(filepath.Join(filepath.Dir(path), "peer.json")); err != nil && !cfg.SetupPending {
			return cfg, 0, 0, fmt.Errorf("setup_key is required for first registration: %w", err)
		}
	}
	if cfg.Hostname == "" {
		cfg.Hostname = "PS5"
	}
	if cfg.LogLevel == "" {
		cfg.LogLevel = "info"
	}
	if cfg.Mode == "" {
		cfg.Mode = "diagnostic"
	}
	if cfg.Mode != "diagnostic" && cfg.Mode != "service" {
		return cfg, 0, 0, errors.New("mode must be diagnostic or service")
	}
	if cfg.ForwardMode == "" {
		if cfg.SetupPending {
			cfg.ForwardMode = "automatic"
		} else {
			cfg.ForwardMode = "manual"
		}
	}
	if cfg.ForwardMode != "automatic" && cfg.ForwardMode != "manual" && cfg.ForwardMode != "disabled" {
		return cfg, 0, 0, errors.New("forward_mode must be automatic, manual or disabled")
	}
	if cfg.StartupTimeout == "" {
		cfg.StartupTimeout = "90s"
	}
	if cfg.DiagnosticDuration == "" {
		cfg.DiagnosticDuration = "60s"
	}
	startup, err := time.ParseDuration(cfg.StartupTimeout)
	if err != nil || startup <= 0 || startup > 120*time.Second {
		return cfg, 0, 0, errors.New("startup_timeout must be between 1ns and 120s")
	}
	diagnostic, err := time.ParseDuration(cfg.DiagnosticDuration)
	if err != nil || diagnostic <= 0 || diagnostic > 90*time.Second {
		return cfg, 0, 0, errors.New("diagnostic_duration must be between 1ns and 90s")
	}
	if err := cfg.validateRuntime(); err != nil {
		return cfg, 0, 0, err
	}
	return cfg, startup, diagnostic, nil
}

func durationOption(value *string, fallback string, min, max time.Duration) (time.Duration, error) {
	if *value == "" {
		*value = fallback
	}
	d, err := time.ParseDuration(*value)
	if err != nil || d < min || d > max {
		return 0, fmt.Errorf("duration %q must be between %s and %s", *value, min, max)
	}
	return d, nil
}

func validPort(port int) bool { return port >= 1 && port <= 65535 }

func validateLocalAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("local_address must be an IP and port: %w", err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.IsUnspecified() || ip.IsMulticast() {
		return errors.New("local_address must contain a specific IP")
	}
	parsedPort, err := strconv.Atoi(port)
	if err != nil || !validPort(parsedPort) {
		return errors.New("local_address needs a valid numeric TCP port")
	}
	if ip.IsLoopback() {
		return nil
	}
	if !ip.IsPrivate() {
		return errors.New("local_address must be loopback or an assigned private PS5 address")
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return fmt.Errorf("check PS5 interface addresses: %w", err)
	}
	for _, addr := range addrs {
		if netAddr, ok := addr.(*net.IPNet); ok {
			if assigned, ok := netip.AddrFromSlice(netAddr.IP); ok && assigned.Unmap() == ip.Unmap() {
				return nil
			}
		}
	}
	return errors.New("local_address is not assigned to this console")
}

func (cfg *config) validateRuntime() error {
	var err error
	if cfg.ForwardMode == "" {
		cfg.ForwardMode = "manual"
	}
	if cfg.ForwardMode != "automatic" && cfg.ForwardMode != "manual" && cfg.ForwardMode != "disabled" {
		return errors.New("forward_mode must be automatic, manual or disabled")
	}
	if cfg.ForwardMode == "automatic" && cfg.Mode != "service" {
		return errors.New("automatic forwarding requires service mode")
	}
	if cfg.AutoLocalIP == "" {
		cfg.AutoLocalIP = "127.0.0.1"
	}
	if err := validateLocalAddress(net.JoinHostPort(cfg.AutoLocalIP, "1")); err != nil {
		return fmt.Errorf("auto_local_ip: %w", err)
	}
	if len(cfg.AutoExcludedPorts) > 128 || len(cfg.AutoPortRanges) > 16 {
		return errors.New("too many automatic port exclusions or ranges")
	}
	seenExcluded := make(map[int]bool)
	for _, port := range cfg.AutoExcludedPorts {
		if !validPort(port) || seenExcluded[port] {
			return errors.New("auto_excluded_ports must contain unique valid ports")
		}
		seenExcluded[port] = true
	}
	for _, r := range cfg.AutoPortRanges {
		if !validPort(r.From) || !validPort(r.To) || r.From > r.To {
			return errors.New("auto_port_ranges must contain valid inclusive ranges")
		}
	}
	if cfg.GlobalConnectionLimit == 0 {
		cfg.GlobalConnectionLimit = 32
	}
	if cfg.GlobalConnectionLimit < 1 || cfg.GlobalConnectionLimit > 256 {
		return errors.New("global_connection_limit must be 1..256")
	}
	if cfg.GlobalUDPSessionLimit == 0 {
		cfg.GlobalUDPSessionLimit = 64
	}
	if cfg.GlobalUDPSessionLimit < 1 || cfg.GlobalUDPSessionLimit > 256 {
		return errors.New("global_udp_session_limit must be 1..256")
	}
	if cfg.LogMaxBytes == 0 {
		cfg.LogMaxBytes = 1 << 20
	}
	if cfg.LogMaxBytes < 64<<10 || cfg.LogMaxBytes > 32<<20 {
		return errors.New("log_max_bytes must be between 65536 and 33554432")
	}
	if cfg.LogBackups == 0 {
		cfg.LogBackups = 3
	}
	if cfg.LogBackups < 1 || cfg.LogBackups > 10 {
		return errors.New("log_backups must be 1..10")
	}
	r := &cfg.runtime
	if r.connectTimeout, err = durationOption(&cfg.ConnectTimeout, "5s", 100*time.Millisecond, 30*time.Second); err != nil {
		return err
	}
	if r.idleTimeout, err = durationOption(&cfg.IdleTimeout, "2m", time.Second, 10*time.Minute); err != nil {
		return err
	}
	if r.reconnectInitial, err = durationOption(&cfg.ReconnectInitial, "1s", time.Second, time.Minute); err != nil {
		return err
	}
	if r.reconnectMax, err = durationOption(&cfg.ReconnectMax, "30s", time.Second, 5*time.Minute); err != nil {
		return err
	}
	if r.reconnectAfter, err = durationOption(&cfg.ReconnectAfter, "2m", 30*time.Second, 30*time.Minute); err != nil {
		return err
	}
	if r.notificationLossAfter, err = durationOption(&cfg.NotificationLossAfter, "20s", 10*time.Second, 10*time.Minute); err != nil {
		return err
	}
	if r.resourceInterval, err = durationOption(&cfg.ResourceInterval, "30s", 5*time.Second, 10*time.Minute); err != nil {
		return err
	}
	if r.reconnectMax < r.reconnectInitial {
		return errors.New("reconnect_max must be at least reconnect_initial")
	}
	ports := make(map[int]bool)
	if len(cfg.TCPForwards) > 16 {
		return errors.New("at most 16 tcp_forwards are allowed")
	}
	names := make(map[string]bool)
	for i := range cfg.TCPForwards {
		f := &cfg.TCPForwards[i]
		if !validPort(f.NetbirdPort) || ports[f.NetbirdPort] {
			return fmt.Errorf("tcp_forwards[%d]: invalid or duplicate netbird_port", i)
		}
		ports[f.NetbirdPort] = true
		if f.Name == "" {
			f.Name = fmt.Sprintf("tcp-%d", f.NetbirdPort)
		}
		if len(f.Name) > 40 || strings.ContainsAny(f.Name, "\r\n\t") {
			return fmt.Errorf("tcp_forwards[%d]: unsafe name", i)
		}
		if f.Name == "echo" || names[f.Name] {
			return fmt.Errorf("tcp_forwards[%d]: duplicate or reserved name", i)
		}
		names[f.Name] = true
		if err := validateLocalAddress(f.LocalAddress); err != nil {
			return fmt.Errorf("tcp_forwards[%d]: %w", i, err)
		}
		if f.MaxConnections == 0 {
			f.MaxConnections = 8
			if f.MaxConnections > cfg.GlobalConnectionLimit {
				f.MaxConnections = cfg.GlobalConnectionLimit
			}
		}
		if f.MaxConnections < 1 || f.MaxConnections > cfg.GlobalConnectionLimit {
			return fmt.Errorf("tcp_forwards[%d]: max_connections exceeds global limit", i)
		}
		if f.IdleTimeout == "" {
			f.IdleTimeout = cfg.IdleTimeout
		}
		if f.idleTimeout, err = durationOption(&f.IdleTimeout, cfg.IdleTimeout, time.Second, 10*time.Minute); err != nil {
			return fmt.Errorf("tcp_forwards[%d] idle_timeout: %w", i, err)
		}
	}
	if len(cfg.UDPForwards) > 16 {
		return errors.New("at most 16 udp_forwards are allowed")
	}
	udpPorts := make(map[int]bool)
	for i := range cfg.UDPForwards {
		f := &cfg.UDPForwards[i]
		if !validPort(f.NetbirdPort) || udpPorts[f.NetbirdPort] {
			return fmt.Errorf("udp_forwards[%d]: invalid or duplicate netbird_port", i)
		}
		udpPorts[f.NetbirdPort] = true
		if f.Name == "" {
			f.Name = fmt.Sprintf("udp-%d", f.NetbirdPort)
		}
		if len(f.Name) > 40 || strings.ContainsAny(f.Name, "\r\n\t") || names[f.Name] || f.Name == "echo" {
			return fmt.Errorf("udp_forwards[%d]: duplicate or unsafe name", i)
		}
		names[f.Name] = true
		if err := validateLocalAddress(f.LocalAddress); err != nil {
			return fmt.Errorf("udp_forwards[%d]: %w", i, err)
		}
		if f.MaxSessions == 0 {
			f.MaxSessions = 16
			if f.MaxSessions > cfg.GlobalUDPSessionLimit {
				f.MaxSessions = cfg.GlobalUDPSessionLimit
			}
		}
		if f.MaxSessions < 1 || f.MaxSessions > cfg.GlobalUDPSessionLimit {
			return fmt.Errorf("udp_forwards[%d]: max_sessions exceeds global limit", i)
		}
		if f.idleTimeout, err = durationOption(&f.IdleTimeout, "30s", 5*time.Second, 10*time.Minute); err != nil {
			return fmt.Errorf("udp_forwards[%d] idle_timeout: %w", i, err)
		}
	}
	if cfg.Echo.Enabled {
		if !validPort(cfg.Echo.Port) || ports[cfg.Echo.Port] {
			return errors.New("echo port is invalid or conflicts with a forward")
		}
		if cfg.Echo.MaxConnections == 0 {
			cfg.Echo.MaxConnections = 4
			if cfg.Echo.MaxConnections > cfg.GlobalConnectionLimit {
				cfg.Echo.MaxConnections = cfg.GlobalConnectionLimit
			}
		}
		if cfg.Echo.MaxConnections < 1 || cfg.Echo.MaxConnections > cfg.GlobalConnectionLimit {
			return errors.New("echo max_connections exceeds global limit")
		}
	} else if cfg.Echo.Port != 0 {
		return errors.New("echo port set while echo is disabled")
	}
	if cfg.Web.Enabled || cfg.Web.LanEnabled {
		if cfg.Mode != "service" {
			return errors.New("web interface requires service mode")
		}
		if cfg.Web.Port == 0 {
			cfg.Web.Port = 19080
		}
		if !validPort(cfg.Web.Port) || ports[cfg.Web.Port] || (cfg.Echo.Enabled && cfg.Web.Port == cfg.Echo.Port) {
			return errors.New("web.port is invalid or conflicts with a TCP listener")
		}
	} else if cfg.Web.Port != 0 {
		return errors.New("web.port set while web is disabled")
	}
	if cfg.ForwardMode == "disabled" && cfg.ManualOverrides {
		return errors.New("manual_overrides requires automatic forwarding")
	}
	if cfg.ManualOverrides && cfg.ForwardMode != "automatic" {
		return errors.New("manual_overrides requires automatic forwarding")
	}
	if cfg.OutboundTest.Enabled {
		host, port, err := net.SplitHostPort(cfg.OutboundTest.Address)
		if err != nil {
			return errors.New("outbound_test.address must be an IP and port")
		}
		if _, err := netip.ParseAddr(host); err != nil {
			return errors.New("outbound_test.address must use a peer IP")
		}
		p, err := strconv.Atoi(port)
		if err != nil || !validPort(p) {
			return errors.New("outbound_test.address needs a numeric TCP port")
		}
		if cfg.OutboundTest.Bytes == 0 {
			cfg.OutboundTest.Bytes = 4096
		}
		if cfg.OutboundTest.Bytes < 1 || cfg.OutboundTest.Bytes > 1<<20 {
			return errors.New("outbound_test.bytes must be 1..1048576")
		}
		if r.outboundInterval, err = durationOption(&cfg.OutboundTest.Interval, "60s", 5*time.Second, 10*time.Minute); err != nil {
			return err
		}
	}
	return nil
}

func existingPrivateKey(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var peer struct {
		PrivateKey string `json:"PrivateKey"`
	}
	if err := json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&peer); err != nil {
		return "", err
	}
	if _, err := wgtypes.ParseKey(peer.PrivateKey); err != nil {
		return "", fmt.Errorf("invalid stored identity: %w", err)
	}
	return peer.PrivateKey, nil
}
