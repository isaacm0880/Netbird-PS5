package main

import (
	"errors"
	"log"
	"net/netip"
	"strings"
	"syscall"
)

func notifyBestEffort(enabled bool, event, message string) {
	log.Printf("notification: event=%s enabled=%t", event, enabled)
	if !enabled {
		return
	}
	log.Printf("notification: event=%s attempt API=/dev/notification0", event)
	n, err := sendPS5Notification(message)
	if err != nil {
		var errno syscall.Errno
		if errors.As(err, &errno) {
			log.Printf("notification: event=%s failed bytes=%d errno=%d error=%v", event, n, errno, err)
		} else {
			log.Printf("notification: event=%s failed bytes=%d error=%v", event, n, err)
		}
		return
	}
	log.Printf("notification: event=%s API write complete bytes=%d", event, n)
}

func notificationIP(assignedIP string) (netip.Addr, bool) {
	assignedIP = strings.TrimSpace(assignedIP)
	ip, err := netip.ParseAddr(assignedIP)
	if err != nil {
		prefix, prefixErr := netip.ParsePrefix(assignedIP)
		if prefixErr != nil {
			return netip.Addr{}, false
		}
		ip = prefix.Addr()
	}
	if !ip.IsValid() || !ip.IsGlobalUnicast() {
		return netip.Addr{}, false
	}
	return ip.Unmap(), true
}

func notifyConnected(enabled bool, assignedIP string) bool {
	ip, valid := notificationIP(assignedIP)
	if !valid {
		log.Printf("notification: event=connected deferred: assigned NetBird IP unavailable or malformed")
		return false
	}
	notifyBestEffort(enabled, "connected", "NetBird connected\nIP: "+ip.String())
	return true
}
