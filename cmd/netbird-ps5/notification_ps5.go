//go:build ps5 && freebsd

package main

import (
	"fmt"
	"syscall"
)

// The /dev/notification0 request layout follows ps5-tailscale's
// console_ps5.go (GPL-3.0; see launcher/netbird/LICENSE.upstream).
// It uses the pure-Go syscall bridge.
func sendPS5Notification(message string) (int, error) {
	const requestSize, messageOffset = 0xC30, 0x2D
	var request [requestSize]byte
	if len(message) >= requestSize-messageOffset {
		return 0, fmt.Errorf("notification too long")
	}
	copy(request[messageOffset:], message)
	fd, err := syscall.Open("/dev/notification0", syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, fmt.Errorf("open /dev/notification0: %w", err)
	}
	defer syscall.Close(fd)
	n, err := syscall.Write(fd, request[:])
	if err != nil {
		return n, fmt.Errorf("write /dev/notification0: %w", err)
	}
	if n != len(request) {
		return n, fmt.Errorf("short notification write: %d", n)
	}
	return n, nil
}
