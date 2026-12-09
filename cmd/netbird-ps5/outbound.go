package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"time"
)

func outboundEchoTest(ctx context.Context, cfg config, dial func(context.Context, string, string) (net.Conn, error)) (time.Duration, int, error) {
	attemptCtx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	dialCtx, cancel := context.WithTimeout(attemptCtx, cfg.runtime.connectTimeout)
	start := time.Now()
	conn, err := dial(dialCtx, "tcp", cfg.OutboundTest.Address)
	cancel()
	if err != nil {
		return 0, 0, fmt.Errorf("overlay dial: %w", err)
	}
	latency := time.Since(start)
	defer conn.Close()
	done := make(chan struct{})
	go func() {
		select {
		case <-attemptCtx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	defer close(done)
	if err := conn.SetDeadline(time.Now().Add(cfg.runtime.idleTimeout)); err != nil {
		return latency, 0, err
	}
	payload := make([]byte, cfg.OutboundTest.Bytes)
	if _, err := rand.Read(payload); err != nil {
		return latency, 0, err
	}
	for sent := 0; sent < len(payload); {
		n, err := conn.Write(payload[sent:])
		sent += n
		if err != nil {
			return latency, sent, fmt.Errorf("overlay write: %w", err)
		}
		if n == 0 {
			return latency, sent, io.ErrShortWrite
		}
	}
	received := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, received); err != nil {
		return latency, len(payload), fmt.Errorf("overlay read: %w", err)
	}
	if !bytes.Equal(payload, received) {
		return latency, len(payload), fmt.Errorf("overlay echo integrity mismatch")
	}
	return latency, len(payload), nil
}
