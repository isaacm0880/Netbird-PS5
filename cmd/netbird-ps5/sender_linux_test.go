//go:build linux

package main

import (
	"io"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestSenderShutdownDeliversEOFWithInheritedDuplicate(t *testing.T) {
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	server := os.NewFile(uintptr(pair[0]), "server")
	client := os.NewFile(uintptr(pair[1]), "client")
	defer server.Close()
	defer client.Close()
	duplicate, err := syscall.Dup(pair[0])
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(duplicate)
	if err := shutdownSender(pair[0]); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		var b [1]byte
		_, err := client.Read(b[:])
		if err == io.EOF {
			done <- nil
		} else {
			done <- err
		}
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected EOF: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("sender did not receive EOF while duplicate remained open")
	}
}
