package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

// resetRegisteredIdentity is called only after the embedded engine has
// stopped. It retains owner-only rollback copies and restores both files if
// updating configuration fails. The live instance lock remains held.
func resetRegisteredIdentity(dir string, cfg config) (config, string, error) {
	if cfg.SetupPending || !cfg.Web.LanEnabled {
		return cfg, "", errors.New("identity reset requires a registered peer and local dashboard")
	}
	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		return cfg, "", err
	}
	suffix := hex.EncodeToString(suffixBytes)
	peer := filepath.Join(dir, "peer.json")
	if st, err := os.Lstat(peer); err != nil || !st.Mode().IsRegular() {
		return cfg, "", fmt.Errorf("peer identity must be a regular file: %v", err)
	}
	if _, err := existingPrivateKey(peer); err != nil {
		return cfg, "", fmt.Errorf("registered peer identity unavailable: %w", err)
	}
	peerBackup := peer + ".reset-" + suffix
	if err := os.Rename(peer, peerBackup); err != nil {
		return cfg, "", fmt.Errorf("back up peer identity: %w", err)
	}
	if err := os.Chmod(peerBackup, 0600); err != nil {
		_ = os.Rename(peerBackup, peer)
		return cfg, "", fmt.Errorf("protect peer backup: %w", err)
	}
	state := filepath.Join(dir, "state.json")
	stateBackup := state + ".reset-" + suffix
	stateMoved := false
	if st, err := os.Lstat(state); err == nil {
		if !st.Mode().IsRegular() {
			_ = os.Rename(peerBackup, peer)
			return cfg, "", errors.New("runtime state must be a regular file")
		}
		if err := os.Rename(state, stateBackup); err != nil {
			_ = os.Rename(peerBackup, peer)
			return cfg, "", fmt.Errorf("back up runtime state: %w", err)
		}
		if err := os.Chmod(stateBackup, 0600); err != nil {
			_ = os.Rename(stateBackup, state)
			_ = os.Rename(peerBackup, peer)
			return cfg, "", fmt.Errorf("protect state backup: %w", err)
		}
		stateMoved = true
	} else if !os.IsNotExist(err) {
		_ = os.Rename(peerBackup, peer)
		return cfg, "", err
	}
	next := cloneConfig(cfg)
	next.SetupPending = true
	next.SetupKey = ""
	if err := writeConfigWithoutLogging(filepath.Join(dir, "config.json"), next); err != nil {
		if stateMoved {
			_ = os.Rename(stateBackup, state)
		}
		if restoreErr := os.Rename(peerBackup, peer); restoreErr != nil {
			return cfg, "", fmt.Errorf("reset config: %v; restoring peer identity failed: %w", err, restoreErr)
		}
		return cfg, "", fmt.Errorf("reset config: %w", err)
	}
	log.Printf("registered identity reset requested; peer and state backed up with suffix %s", suffix)
	return next, suffix, nil
}
