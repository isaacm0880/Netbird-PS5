package main

import (
	"crypto/x509"
	_ "embed"
	"fmt"
	"os"
)

//go:embed assets/ca-certificates.crt
var bundledCAs []byte

// provisionCABundle installs the pinned trust bundle only on a fresh install.
// An administrator-provided bundle is never overwritten.
func provisionCABundle(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(bundledCAs) || len(pool.Subjects()) == 0 {
		return fmt.Errorf("bundled CA trust store is empty")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, writeErr := f.Write(bundledCAs)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return fmt.Errorf("write CA bundle: %v, %v, %v", writeErr, syncErr, closeErr)
	}
	return nil
}
