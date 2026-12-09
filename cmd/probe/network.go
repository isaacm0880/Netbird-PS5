package main

import (
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"sync"
	"time"
)

func test(name string, fn func() error) bool {
	fmt.Printf("[TEST] %s\n", name)
	if err := fn(); err != nil {
		fmt.Printf("[FAIL] %s: %v\n", name, err)
		return false
	} else {
		fmt.Printf("[PASS] %s\n", name)
		return true
	}
}

func networkProbe() bool {
	passed, failed := 0, 0
	run := func(name string, fn func() error) {
		if test(name, fn) {
			passed++
		} else {
			failed++
		}
	}
	run("Cryptographic random", func() error {
		b := make([]byte, 32)
		_, err := rand.Read(b)
		return err
	})

	run("Network interfaces", func() error {
		ifaces, err := net.Interfaces()
		if err != nil {
			return err
		}
		for _, iface := range ifaces {
			fmt.Printf("Interface: %s MTU=%d flags=%s\n",
				iface.Name, iface.MTU, iface.Flags)
			addrs, err := iface.Addrs()
			if err != nil {
				fmt.Println("Address error:", err)
				continue
			}
			for _, addr := range addrs {
				fmt.Println("Address:", addr)
			}
		}
		return nil
	})

	tcpPassed, tcpFailed := 0, 0
	for i := 1; i <= 20; i++ {
		clientErr, serverErr := tcpRoundTrip()
		if clientErr == nil && serverErr == nil {
			tcpPassed++
			fmt.Printf("[PASS] TCP loopback iteration %d\n", i)
		} else {
			tcpFailed++
			fmt.Printf("[FAIL] TCP loopback iteration %d: client=%v server=%v\n", i, clientErr, serverErr)
		}
	}
	fmt.Printf("TCP loopback: passed=%d failed=%d\n", tcpPassed, tcpFailed)
	passed += tcpPassed
	failed += tcpFailed

	run("UDP loopback", func() error {
		c, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(2 * time.Second))

		_, err = c.WriteTo([]byte("OK"), c.LocalAddr())
		if err != nil {
			return err
		}

		b := make([]byte, 32)
		n, _, err := c.ReadFrom(b)
		if err != nil {
			return err
		}
		if string(b[:n]) != "OK" {
			return fmt.Errorf("unexpected packet")
		}
		return nil
	})

	run("Outbound TCP", func() error {
		c, err := net.DialTimeout("tcp4", "1.1.1.1:443", 3*time.Second)
		if err != nil {
			return err
		}
		return c.Close()
	})

	run("DNS resolution", func() error {
		addrs, err := net.LookupHost("netbird.io")
		fmt.Println("DNS results:", addrs)
		return err
	})

	run("HTTPS and TLS", func() error {
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Get("https://netbird.io")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		fmt.Println("HTTP status:", resp.Status)
		return nil
	})

	run("Goroutines and garbage collection", func() error {
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				runtime.Gosched()
			}()
		}
		wg.Wait()
		runtime.GC()
		return nil
	})

	fmt.Printf("Networking probe finished: passed=%d failed=%d\n", passed, failed)
	return failed == 0
}

// tcpRoundTrip returns the two sides' errors independently so an EOF can be
// diagnosed without losing the server's result. Each connection has a shared
// deadline, and the listener is closed before waiting for the server to exit.
func tcpRoundTrip() (clientErr, serverErr error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen: %w", err), nil
	}
	serverDone := make(chan error, 1)
	deadline := time.Now().Add(2 * time.Second)
	go func() {
		serverDone <- serverExchange(l, deadline)
	}()

	c, err := net.DialTimeout("tcp4", l.Addr().String(), time.Until(deadline))
	if err != nil {
		clientErr = fmt.Errorf("dial: %w", err)
	} else {
		clientErr = clientExchange(c, deadline)
		if err := c.Close(); err != nil && clientErr == nil {
			clientErr = fmt.Errorf("close: %w", err)
		}
	}
	// Closing the listener releases Accept if Dial failed. The server either
	// completed the exchange or its deadline bounds the remaining wait.
	if err := l.Close(); err != nil && clientErr == nil {
		clientErr = fmt.Errorf("close listener: %w", err)
	}
	serverErr = <-serverDone
	return clientErr, serverErr
}

func serverExchange(l net.Listener, deadline time.Time) (result error) {
	c, err := l.Accept()
	if err != nil {
		return fmt.Errorf("accept: %w", err)
	}
	defer func() {
		if err := c.Close(); err != nil && result == nil {
			result = fmt.Errorf("close: %w", err)
		}
	}()
	if err := c.SetDeadline(deadline); err != nil {
		return fmt.Errorf("set deadline: %w", err)
	}
	b := make([]byte, 4)
	if _, err := io.ReadFull(c, b); err != nil {
		return fmt.Errorf("read PING: %w", err)
	}
	if string(b) != "PING" {
		return fmt.Errorf("expected PING, got %q", b)
	}
	if err := writeFull(c, []byte("PONG")); err != nil {
		return fmt.Errorf("write PONG: %w", err)
	}
	if _, err := io.ReadFull(c, b[:3]); err != nil {
		return fmt.Errorf("read ACK: %w", err)
	}
	if string(b[:3]) != "ACK" {
		return fmt.Errorf("expected ACK, got %q", b[:3])
	}
	return nil
}

func clientExchange(c net.Conn, deadline time.Time) error {
	if err := c.SetDeadline(deadline); err != nil {
		return fmt.Errorf("set deadline: %w", err)
	}
	if err := writeFull(c, []byte("PING")); err != nil {
		return fmt.Errorf("write PING: %w", err)
	}
	b := make([]byte, 4)
	if _, err := io.ReadFull(c, b); err != nil {
		return fmt.Errorf("read PONG: %w", err)
	}
	if string(b) != "PONG" {
		return fmt.Errorf("expected PONG, got %q", b)
	}
	if err := writeFull(c, []byte("ACK")); err != nil {
		return fmt.Errorf("write ACK: %w", err)
	}
	return nil
}

func writeFull(c net.Conn, b []byte) error {
	n, err := c.Write(b)
	if err != nil {
		return err
	}
	if n != len(b) {
		return fmt.Errorf("short write: wrote %d of %d bytes", n, len(b))
	}
	return nil
}
