package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"fmt"
	"sync/atomic"
	"time"
)

type pairingState struct {
	code  string
	until time.Time
}

var dashboardPairing atomic.Pointer[pairingState]

// A 128-bit code is shown only through the native console notification. The
// browser sends it over the local dashboard's TLS connection, then receives
// a short-lived, HttpOnly session cookie. It is never persisted or logged.
func newPairingCode() (string, error) {
	data := make([]byte, 16)
	if _, err := rand.Read(data); err != nil {
		return "", fmt.Errorf("generate pairing code: %w", err)
	}
	code := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(data)
	dashboardPairing.Store(&pairingState{code: code, until: time.Now().Add(30 * time.Minute)})
	return code, nil
}

func validPairingCode(code string) bool {
	state := dashboardPairing.Load()
	return state != nil && time.Now().Before(state.until) && subtle.ConstantTimeCompare([]byte(code), []byte(state.code)) == 1
}

func disablePairing() { dashboardPairing.Store(nil) }
