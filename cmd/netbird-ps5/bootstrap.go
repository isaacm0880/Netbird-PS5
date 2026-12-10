package main

import (
	"encoding/json"
	"fmt"
	"os"
)

// ensureDefaultConfig creates only the first-install configuration. Existing
// installations retain their explicit forwarding and dashboard choices.
func ensureDefaultConfig(path string) (bool, error) {
	if _, err := os.Stat(path); err == nil {
		return false, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	cfg := config{SetupPending: true, ForwardMode: "automatic", Mode: "service", Hostname: "PS5", ManagementURL: "https://api.netbird.io:443", Web: webConfig{Enabled: true, LanEnabled: true, Port: 19080}}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return false, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, writeErr := f.Write(append(data, '\n'))
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return false, fmt.Errorf("create default configuration: %v, %v, %v", writeErr, syncErr, closeErr)
	}
	return true, nil
}
