package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProvisionCABundleFreshAndPreservesExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ca.crt")
	if err := provisionCABundle(path); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("bundle permissions: %v %v", st, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) != len(bundledCAs) {
		t.Fatal("bundle content mismatch")
	}
	if err := os.WriteFile(path, []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := provisionCABundle(path); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil || string(data) != "custom" {
		t.Fatal("existing bundle overwritten")
	}
}
