package main

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalTLSCertificatePersistsAndCoversIP(t *testing.T) {
	dir := t.TempDir()
	ip := netip.MustParseAddr("192.168.0.212")
	first, fp, err := localTLSCert(dir, ip)
	if err != nil || len(first.Certificate) == 0 || len(fp) != 64 {
		t.Fatalf("TLS setup: %v %s", err, fp)
	}
	_, again, err := localTLSCert(dir, ip)
	if err != nil || again != fp {
		t.Fatalf("TLS identity changed: %v", err)
	}
	if _, rotated, err := localTLSCert(dir, netip.MustParseAddr("192.168.0.213")); err != nil || rotated == fp {
		t.Fatalf("LAN IP change did not renew certificate: %v", err)
	}
	st, err := os.Stat(filepath.Join(dir, "dashboard-key.pem"))
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("key permissions: %v %v", st, err)
	}
}
