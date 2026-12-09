package main

import (
	"fmt"
	"os"
	"runtime"
	"time"
)

func main() {
	if err := os.Setenv("SSL_CERT_FILE", "/data/netbird/ca-certificates.crt"); err != nil {
		fmt.Printf("set SSL_CERT_FILE: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("netbird-probe: go=%s os=%s arch=%s pid=%d pagesize=%d gomaxprocs=%d\n",
		runtime.Version(), runtime.GOOS, runtime.GOARCH, os.Getpid(), os.Getpagesize(), runtime.GOMAXPROCS(0))
	now := time.Now().UTC().Format(time.RFC3339)
	fmt.Printf("netbird-probe: time=%s\n", now)
	if err := os.MkdirAll("/data/netbird", 0700); err != nil {
		fmt.Printf("mkdir: %v\n", err)
		os.Exit(1)
	}
	f, err := os.OpenFile("/data/netbird/probe.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		fmt.Printf("open: %v\n", err)
		os.Exit(1)
	}
	if _, err := fmt.Fprintf(f, "probe started %s\n", now); err != nil {
		fmt.Printf("write log: %v\n", err)
		f.Close()
		os.Exit(1)
	}
	if err = f.Close(); err != nil {
		fmt.Printf("close: %v\n", err)
		os.Exit(1)
	}
	if !networkProbe() {
		fmt.Println("netbird-probe: failure")
		os.Exit(1)
	}
	fmt.Println("netbird-probe: success")
}
