package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const dataDir = "/data/netbird"
const caPath = dataDir + "/ca-certificates.crt"

type config struct {
	ManagementURL      string `json:"management_url"`
	SetupKey           string `json:"setup_key"`
	Hostname           string `json:"hostname"`
	LogLevel           string `json:"log_level"`
	StartupTimeout     string `json:"startup_timeout"`
	DiagnosticDuration string `json:"diagnostic_duration"`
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
		if _, err := existingPrivateKey(filepath.Join(filepath.Dir(path), "peer.json")); err != nil {
			return cfg, 0, 0, fmt.Errorf("setup_key is required for first registration: %w", err)
		}
	}
	if cfg.Hostname == "" {
		cfg.Hostname = "PS5"
	}
	if cfg.LogLevel == "" {
		cfg.LogLevel = "info"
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
	return cfg, startup, diagnostic, nil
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
