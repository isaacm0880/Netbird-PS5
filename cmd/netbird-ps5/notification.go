package main

import (
	"log"
	"net/netip"
)

func notifyBestEffort(enabled bool, message string) {
	if !enabled {
		return
	}
	if err := sendPS5Notification(message); err != nil {
		log.Printf("PS5 notification unavailable: %v", err)
	}
}

func notifyConnected(enabled bool, assignedIP string) bool {
	ip, err := netip.ParseAddr(assignedIP)
	if err != nil || !ip.IsValid() || !ip.IsGlobalUnicast() {
		return false
	}
	notifyBestEffort(enabled, "NetBird connected\nIP: "+ip.String())
	return true
}
