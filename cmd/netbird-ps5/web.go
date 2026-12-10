package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type webRequest struct {
	action            string
	setup             setupInput
	rules             []forwardConfig
	udpRules          []udpForwardConfig
	echo              echoConfig
	forwardMode       string
	manualOverrides   bool
	autoExcludedPorts []int
	autoPortRanges    []portRange
	autoLocalIP       string
	webSettings       webConfig
	control           string
	confirmation      string
	advanced          advancedInput
	notifications     bool
	lossAfter         string
	reply             chan webResponse
}

type advancedInput struct {
	Hostname              string `json:"hostname"`
	ManagementURL         string `json:"management_url"`
	LogLevel              string `json:"log_level"`
	GlobalConnectionLimit int    `json:"global_connection_limit"`
	GlobalUDPSessionLimit int    `json:"global_udp_session_limit"`
	ConnectTimeout        string `json:"connect_timeout"`
	IdleTimeout           string `json:"idle_timeout"`
	ResourceInterval      string `json:"resource_interval"`
	LogMaxBytes           int64  `json:"log_max_bytes"`
	LogBackups            int    `json:"log_backups"`
}

func (input advancedInput) apply(cfg *config) {
	cfg.Hostname, cfg.ManagementURL, cfg.LogLevel = input.Hostname, input.ManagementURL, input.LogLevel
	cfg.GlobalConnectionLimit, cfg.GlobalUDPSessionLimit = input.GlobalConnectionLimit, input.GlobalUDPSessionLimit
	cfg.ConnectTimeout, cfg.IdleTimeout, cfg.ResourceInterval = input.ConnectTimeout, input.IdleTimeout, input.ResourceInterval
	cfg.LogMaxBytes, cfg.LogBackups = input.LogMaxBytes, input.LogBackups
}

var dashboardToken atomic.Value // string shared by LAN and overlay servers
var dashboardAuthEpoch atomic.Uint64

type webResponse struct {
	value any
	err   error
}

type webRuleView struct {
	SetupPending          bool               `json:"setup_pending"`
	Hostname              string             `json:"hostname"`
	ManagementURL         string             `json:"management_url"`
	ForwardMode           string             `json:"forward_mode"`
	ManualOverrides       bool               `json:"manual_overrides"`
	AutoExcludedPorts     []int              `json:"auto_excluded_ports"`
	AutoPortRanges        []portRange        `json:"auto_port_ranges"`
	AutoLocalIP           string             `json:"auto_local_ip"`
	AutomaticTCPAvailable bool               `json:"automatic_tcp_available"`
	AutomaticUDPAvailable bool               `json:"automatic_udp_available"`
	WebLANEnabled         bool               `json:"web_lan_enabled"`
	WebEnabled            bool               `json:"web_enabled"`
	LogLevel              string             `json:"log_level"`
	GlobalConnectionLimit int                `json:"global_connection_limit"`
	GlobalUDPSessionLimit int                `json:"global_udp_session_limit"`
	ConnectTimeout        string             `json:"connect_timeout"`
	IdleTimeout           string             `json:"idle_timeout"`
	ResourceInterval      string             `json:"resource_interval"`
	LogMaxBytes           int64              `json:"log_max_bytes"`
	LogBackups            int                `json:"log_backups"`
	TCPForwards           []forwardConfig    `json:"tcp_forwards"`
	UDPForwards           []udpForwardConfig `json:"udp_forwards"`
	Echo                  echoConfig         `json:"echo"`
	Notifications         bool               `json:"notifications"`
	NotificationLossAfter string             `json:"notification_loss_after"`
	WebPort               int                `json:"web_port"`
}

func configView(cfg config) webRuleView {
	return webRuleView{SetupPending: cfg.SetupPending, Hostname: cfg.Hostname, ManagementURL: cfg.ManagementURL,
		ForwardMode: cfg.ForwardMode, ManualOverrides: cfg.ManualOverrides, AutoExcludedPorts: cfg.AutoExcludedPorts,
		AutoPortRanges: cfg.AutoPortRanges, AutoLocalIP: cfg.AutoLocalIP, AutomaticTCPAvailable: true,
		AutomaticUDPAvailable: true, WebLANEnabled: cfg.Web.LanEnabled, WebEnabled: cfg.Web.Enabled,
		LogLevel: cfg.LogLevel, GlobalConnectionLimit: cfg.GlobalConnectionLimit, GlobalUDPSessionLimit: cfg.GlobalUDPSessionLimit,
		ConnectTimeout: cfg.ConnectTimeout, IdleTimeout: cfg.IdleTimeout, ResourceInterval: cfg.ResourceInterval,
		LogMaxBytes: cfg.LogMaxBytes, LogBackups: cfg.LogBackups,
		TCPForwards: cfg.TCPForwards, UDPForwards: cfg.UDPForwards, Echo: cfg.Echo,
		Notifications: cfg.notificationsEnabled(), NotificationLossAfter: cfg.NotificationLossAfter, WebPort: cfg.Web.Port}
}

type webPeerView struct {
	Name      string `json:"name"`
	IP        string `json:"ip"`
	Connected bool   `json:"connected"`
	Relayed   bool   `json:"relayed"`
}

type webCounterView struct {
	Name         string `json:"name"`
	Protocol     string `json:"protocol"`
	Active       int64  `json:"active"`
	Connections  uint64 `json:"connections"`
	Rejected     uint64 `json:"rejected"`
	BytesToLocal uint64 `json:"bytes_to_local"`
	BytesToPeer  uint64 `json:"bytes_to_peer"`
}

type webStatusView struct {
	Phase               string           `json:"phase"`
	Error               string           `json:"error,omitempty"`
	LANIP               string           `json:"lan_ip"`
	Hostname            string           `json:"hostname"`
	ForwardMode         string           `json:"forward_mode"`
	PID                 int              `json:"pid"`
	UptimeSeconds       int64            `json:"uptime_seconds"`
	WebConnections      int64            `json:"web_connections"`
	ManagementConnected bool             `json:"management_connected"`
	SignalConnected     bool             `json:"signal_connected"`
	AssignedIP          string           `json:"assigned_ip"`
	Peers               []webPeerView    `json:"peers"`
	Forwards            []webCounterView `json:"forwards"`
}

type setupInput struct {
	Hostname      string `json:"hostname"`
	ManagementURL string `json:"management_url"`
	SetupKey      string `json:"setup_key"`
	ForwardMode   string `json:"forward_mode"`
}

type webService struct {
	server   *http.Server
	listener net.Listener
	limited  *limitListener
	wg       sync.WaitGroup
}

type limitListener struct {
	net.Listener
	sem    chan struct{}
	active atomic.Int64
}

type limitConn struct {
	net.Conn
	owner    *limitListener
	once     sync.Once
	closeErr error
}

func (c *limitConn) Close() error {
	c.once.Do(func() { c.closeErr = c.Conn.Close(); <-c.owner.sem; c.owner.active.Add(-1) })
	return c.closeErr
}

func (l *limitListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.sem <- struct{}{}:
			l.active.Add(1)
			return &limitConn{Conn: conn, owner: l}, nil
		default:
			_ = conn.Close()
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func webToken(path string) (string, error) {
	read := func() (string, error) {
		st, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 128 {
			return "", errors.New("web token file must be regular and owner-only (chmod 600)")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		value := strings.TrimSpace(string(data))
		decoded, err := hex.DecodeString(value)
		if err != nil || len(decoded) != 32 {
			return "", errors.New("web token must contain 64 hexadecimal characters")
		}
		return value, nil
	}
	if value, err := read(); err == nil || !errors.Is(err, os.ErrNotExist) {
		return value, err
	}
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return read()
	}
	if err != nil {
		return "", err
	}
	value := hex.EncodeToString(bytes)
	_, writeErr := io.WriteString(f, value+"\n")
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return "", errors.Join(writeErr, syncErr, closeErr)
	}
	log.Printf("web authentication token created at %s; token value is not logged", path)
	return value, nil
}

func rotateWebToken(path string) (string, error) {
	if _, err := webToken(path); err != nil {
		return "", err
	}
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	value := hex.EncodeToString(bytes)
	f, err := os.CreateTemp(filepath.Dir(path), ".web-token-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return "", err
	}
	if _, err := io.WriteString(f, value+"\n"); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return "", err
	}
	log.Printf("web authentication token rotated; token value is not logged")
	dashboardToken.Store(value)
	dashboardAuthEpoch.Add(1)
	return value, nil
}

func startWeb(ctx context.Context, cfg config, listen func(string) (net.Listener, error), requests chan<- webRequest, tokenPath string) (*webService, error) {
	if !cfg.Web.Enabled {
		return nil, nil
	}
	token, err := webToken(tokenPath)
	if err != nil {
		return nil, fmt.Errorf("web authentication: %w", err)
	}
	dashboardToken.Store(token)
	listener, err := listen(net.JoinHostPort("", fmt.Sprint(cfg.Web.Port)))
	if err != nil {
		return nil, fmt.Errorf("web overlay listen: %w", err)
	}
	limited := &limitListener{Listener: listener, sem: make(chan struct{}, 8)}
	mux := http.NewServeMux()
	service := &webService{listener: limited, limited: limited}
	ask := func(r *http.Request, req webRequest) (webResponse, error) {
		req.reply = make(chan webResponse, 1)
		select {
		case requests <- req:
		case <-r.Context().Done():
			return webResponse{}, r.Context().Err()
		case <-ctx.Done():
			return webResponse{}, ctx.Err()
		}
		select {
		case result := <-req.reply:
			return result, result.err
		case <-r.Context().Done():
			return webResponse{}, r.Context().Err()
		case <-ctx.Done():
			return webResponse{}, ctx.Err()
		}
	}
	jsonReply := func(w http.ResponseWriter, value any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(value)
	}
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, webHTML)
	})
	mux.HandleFunc("GET /app.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = io.WriteString(w, webJS)
	})
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = io.WriteString(w, webCSS)
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		result, err := ask(r, webRequest{action: "status"})
		if err != nil {
			http.Error(w, "status unavailable", 503)
			return
		}
		jsonReply(w, result.value)
	})
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, r *http.Request) {
		result, err := ask(r, webRequest{action: "config"})
		if err != nil {
			http.Error(w, "configuration unavailable", 503)
			return
		}
		jsonReply(w, result.value)
	})
	mux.HandleFunc("GET /api/logs", func(w http.ResponseWriter, r *http.Request) {
		lines, err := safeLogTail(dataDir+"/netbird-ps5.log", 64<<10)
		if err != nil {
			http.Error(w, "logs unavailable", 503)
			return
		}
		jsonReply(w, map[string]string{"text": lines})
	})
	mux.HandleFunc("POST /api/rules", func(w http.ResponseWriter, r *http.Request) {
		if !validWebMutation(r) {
			http.Error(w, "request origin or content type rejected", 403)
			return
		}
		var body struct {
			TCPForwards *[]forwardConfig `json:"tcp_forwards"`
			Echo        *echoConfig      `json:"echo"`
		}
		if err := decodeWebBody(w, r, &body); err != nil {
			http.Error(w, "invalid rules: "+err.Error(), 400)
			return
		}
		if body.TCPForwards == nil || body.Echo == nil {
			http.Error(w, "tcp_forwards and echo are required", 400)
			return
		}
		_, err := ask(r, webRequest{action: "rules", rules: *body.TCPForwards, echo: *body.Echo})
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonReply(w, map[string]bool{"applied": true})
	})
	mux.HandleFunc("POST /api/udp-rules", func(w http.ResponseWriter, r *http.Request) {
		if !validWebMutation(r) {
			http.Error(w, "request origin or content type rejected", 403)
			return
		}
		var body struct {
			Rules *[]udpForwardConfig `json:"udp_forwards"`
		}
		if err := decodeWebBody(w, r, &body); err != nil || body.Rules == nil {
			http.Error(w, "invalid UDP rules", 400)
			return
		}
		_, err := ask(r, webRequest{action: "udp_rules", udpRules: *body.Rules})
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonReply(w, map[string]bool{"restart_required": true})
	})
	mux.HandleFunc("POST /api/forwarding", func(w http.ResponseWriter, r *http.Request) {
		if !validWebMutation(r) {
			http.Error(w, "request origin or content type rejected", 403)
			return
		}
		var body struct {
			Mode      string      `json:"forward_mode"`
			Overrides bool        `json:"manual_overrides"`
			Excluded  []int       `json:"auto_excluded_ports"`
			Ranges    []portRange `json:"auto_port_ranges"`
			LocalIP   string      `json:"auto_local_ip"`
		}
		if err := decodeWebBody(w, r, &body); err != nil {
			http.Error(w, "invalid forwarding settings: "+err.Error(), 400)
			return
		}
		_, err := ask(r, webRequest{action: "forwarding", forwardMode: body.Mode, manualOverrides: body.Overrides, autoExcludedPorts: body.Excluded, autoPortRanges: body.Ranges, autoLocalIP: body.LocalIP})
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonReply(w, map[string]bool{"applied": true})
	})
	mux.HandleFunc("POST /api/notifications", func(w http.ResponseWriter, r *http.Request) {
		if !validWebMutation(r) {
			http.Error(w, "request origin or content type rejected", 403)
			return
		}
		var body struct {
			Notifications *bool  `json:"notifications"`
			LossAfter     string `json:"notification_loss_after"`
		}
		if err := decodeWebBody(w, r, &body); err != nil || body.Notifications == nil {
			http.Error(w, "invalid notification settings", 400)
			return
		}
		_, err := ask(r, webRequest{action: "notifications", notifications: *body.Notifications, lossAfter: body.LossAfter})
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonReply(w, map[string]bool{"applied": true})
	})
	mux.HandleFunc("POST /api/setup", func(w http.ResponseWriter, r *http.Request) {
		if !validWebMutation(r) {
			http.Error(w, "request origin or content type rejected", 403)
			return
		}
		var body setupInput
		if err := decodeWebBody(w, r, &body); err != nil {
			http.Error(w, "invalid setup request", 400)
			return
		}
		_, err := ask(r, webRequest{action: "setup", setup: body})
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonReply(w, map[string]bool{"accepted": true})
	})
	mux.HandleFunc("POST /api/web-settings", func(w http.ResponseWriter, r *http.Request) {
		if !validWebMutation(r) {
			http.Error(w, "request origin or content type rejected", 403)
			return
		}
		var body webConfig
		if err := decodeWebBody(w, r, &body); err != nil {
			http.Error(w, "invalid dashboard settings", 400)
			return
		}
		_, err := ask(r, webRequest{action: "web_settings", webSettings: body})
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonReply(w, map[string]bool{"restart_required": true})
	})
	mux.HandleFunc("POST /api/connection", func(w http.ResponseWriter, r *http.Request) {
		if !validWebMutation(r) {
			http.Error(w, "request origin or content type rejected", 403)
			return
		}
		var body struct {
			Action string `json:"action"`
		}
		if err := decodeWebBody(w, r, &body); err != nil {
			http.Error(w, "invalid connection action", 400)
			return
		}
		_, err := ask(r, webRequest{action: "connection", control: body.Action})
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonReply(w, map[string]bool{"accepted": true})
	})
	mux.HandleFunc("POST /api/identity/reset", func(w http.ResponseWriter, r *http.Request) {
		if !validWebMutation(r) {
			http.Error(w, "request origin or content type rejected", 403)
			return
		}
		var body struct {
			Confirm string `json:"confirm"`
		}
		if err := decodeWebBody(w, r, &body); err != nil {
			http.Error(w, "invalid reset request", 400)
			return
		}
		_, err := ask(r, webRequest{action: "identity_reset", confirmation: body.Confirm})
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonReply(w, map[string]bool{"accepted": true})
	})
	mux.HandleFunc("POST /api/advanced", func(w http.ResponseWriter, r *http.Request) {
		if !validWebMutation(r) {
			http.Error(w, "request origin or content type rejected", 403)
			return
		}
		var body advancedInput
		if err := decodeWebBody(w, r, &body); err != nil {
			http.Error(w, "invalid advanced settings", 400)
			return
		}
		_, err := ask(r, webRequest{action: "advanced", advanced: body})
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonReply(w, map[string]bool{"restart_required": true})
	})
	mux.HandleFunc("POST /api/auth/rotate", func(w http.ResponseWriter, r *http.Request) {
		if !validWebMutation(r) {
			http.Error(w, "request origin or content type rejected", 403)
			return
		}
		value, err := rotateWebToken(tokenPath)
		if err != nil {
			http.Error(w, "credential rotation failed", 500)
			return
		}
		dashboardToken.Store(value)
		jsonReply(w, map[string]bool{"rotated": true})
	})
	service.server = &http.Server{Handler: webSecurity(token, mux), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
	service.wg.Add(1)
	go func() {
		defer service.wg.Done()
		if err := service.server.Serve(limited); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("web server stopped: %v", err)
		}
	}()
	log.Printf("web status interface started on NetBird port %d; max_http_connections=8", cfg.Web.Port)
	return service, nil
}

func (s *webService) Stop() {
	if s == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.server.Shutdown(ctx); err != nil {
		_ = s.server.Close()
	}
	_ = s.listener.Close()
	s.wg.Wait()
}

func webSecurity(token string, next http.Handler) http.Handler {
	type attempt struct {
		failures int
		until    time.Time
	}
	type session struct {
		until time.Time
		epoch uint64
	}
	var mu sync.Mutex
	blocked := make(map[string]attempt)
	sessions := make(map[string]session)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		// The static shell contains no configuration or status. Serving it
		// before authentication avoids browser-specific Basic prompt hangs.
		if r.Method == "GET" && (r.URL.Path == "/" || r.URL.Path == "/app.js" || r.URL.Path == "/style.css") {
			next.ServeHTTP(w, r)
			return
		}
		remote, _, _ := net.SplitHostPort(r.RemoteAddr)
		mu.Lock()
		entry := blocked[remote]
		if time.Now().After(entry.until) {
			entry = attempt{}
		}
		cookieValid := false
		if cookie, err := r.Cookie("nbps5_session"); err == nil {
			state, exists := sessions[cookie.Value]
			cookieValid = exists && time.Now().Before(state.until) && state.epoch == dashboardAuthEpoch.Load()
		}
		limited := !cookieValid && entry.failures >= 5
		if !limited && !cookieValid && r.URL.Path != "/api/auth-state" {
			if len(blocked) > 256 {
				blocked = make(map[string]attempt)
			}
			entry.failures++
			entry.until = time.Now().Add(time.Minute)
			blocked[remote] = entry
		}
		mu.Unlock()
		if limited {
			http.Error(w, "too many authentication attempts; retry later", 429)
			return
		}
		current := token
		if value, ok := dashboardToken.Load().(string); ok && value != "" {
			current = value
		}
		if r.Method == "POST" && r.URL.Path == "/api/login" {
			if !validWebMutation(r) {
				http.Error(w, "request origin or content type rejected", 403)
				return
			}
			var body struct {
				Code string `json:"code"`
			}
			if err := decodeWebBody(w, r, &body); err != nil {
				http.Error(w, "invalid login request", 400)
				return
			}
			if subtle.ConstantTimeCompare([]byte(body.Code), []byte(current)) != 1 && !validPairingCode(body.Code) {
				http.Error(w, "invalid access code", 401)
				return
			}
			bytes := make([]byte, 32)
			if _, err := rand.Read(bytes); err != nil {
				http.Error(w, "login unavailable", 503)
				return
			}
			id := hex.EncodeToString(bytes)
			mu.Lock()
			if len(sessions) >= 32 {
				sessions = make(map[string]session)
			}
			sessions[id] = session{until: time.Now().Add(12 * time.Hour), epoch: dashboardAuthEpoch.Load()}
			delete(blocked, remote)
			mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "nbps5_session", Value: id, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: 12 * 60 * 60})
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"authenticated":true}`)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/api/auth-state" {
			valid := false
			if cookie, err := r.Cookie("nbps5_session"); err == nil {
				mu.Lock()
				state, exists := sessions[cookie.Value]
				valid = exists && time.Now().Before(state.until) && state.epoch == dashboardAuthEpoch.Load()
				mu.Unlock()
			}
			w.Header().Set("Content-Type", "application/json")
			if valid {
				_, _ = io.WriteString(w, `{"authenticated":true}`)
			} else {
				_, _ = io.WriteString(w, `{"authenticated":false}`)
			}
			return
		}
		if cookie, err := r.Cookie("nbps5_session"); err == nil {
			mu.Lock()
			state, exists := sessions[cookie.Value]
			valid := exists && time.Now().Before(state.until) && state.epoch == dashboardAuthEpoch.Load()
			mu.Unlock()
			if valid {
				next.ServeHTTP(w, r)
				return
			}
		}
		username, password, ok := r.BasicAuth()
		if !ok || username != "netbird" || subtle.ConstantTimeCompare([]byte(password), []byte(current)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="NetBird PS5"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		delete(blocked, remote)
		mu.Unlock()
		next.ServeHTTP(w, r)
	})
}

func validWebMutation(r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" || r.Header.Get("X-NetBird-Request") != "1" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host != r.Host || (r.TLS != nil && u.Scheme != "https") {
			return false
		}
	}
	return true
}

func decodeWebBody(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON value")
	}
	return nil
}

func safeLogTail(path string, max int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	start := st.Size() - max
	if start < 0 {
		start = 0
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, max))
	if err != nil {
		return "", err
	}
	var lines []string
	for _, line := range strings.Split(string(data), "\n") {
		if !safeDiagnosticLine(line) {
			continue
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), nil
}

func safeDiagnosticLine(line string) bool {
	if len(line) < 21 || line[4] != '/' || line[7] != '/' || line[10] != ' ' || line[13] != ':' || line[16] != ':' || line[19] != ' ' {
		return false
	}
	message := line[20:]
	lower := strings.ToLower(line)
	for _, secret := range []string{"setup_key", "privatekey", "private_key", "authorization", "bearer ", "token="} {
		if strings.Contains(lower, secret) {
			return false
		}
	}
	for _, prefix := range []string{"resource stats:", "forward stats:", "UDP forward stats:", "service connection state:", "connection progress:", "connection finished:", "UDP session finished:", "configuration reload applied:", "configuration reload rejected:", "notification: event="} {
		if strings.HasPrefix(message, prefix) {
			return true
		}
	}
	return false
}
