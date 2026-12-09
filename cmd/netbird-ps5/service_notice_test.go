package main

import (
	"testing"
	"time"
)

func TestConnectivityNoticeDebouncesAndRestoresOnce(t *testing.T) {
	var n connectivityNotice
	start := time.Unix(100, 0)
	check := func(connected bool, offset time.Duration, wantLost, wantRestored bool) {
		t.Helper()
		lost, restored := n.Observe(connected, start.Add(offset), 20*time.Second)
		if lost != wantLost || restored != wantRestored {
			t.Fatalf("at %s connected=%t: got (%t,%t) want (%t,%t)", offset, connected, lost, restored, wantLost, wantRestored)
		}
	}
	check(false, 0, false, false) // Initial startup is not a network outage.
	check(true, time.Second, false, false)
	check(false, 2*time.Second, false, false)
	check(true, 10*time.Second, false, false) // Transient loss: no pop-up.
	check(false, 20*time.Second, false, false)
	check(false, 39*time.Second, false, false)
	check(false, 40*time.Second, true, false)
	check(false, 60*time.Second, false, false) // Reconnect retries do not repeat it.
	check(true, 61*time.Second, false, true)
	check(true, 70*time.Second, false, false)
	check(false, 80*time.Second, false, false)
	check(false, 100*time.Second, true, false)
	check(true, 101*time.Second, false, true)
}

func TestNotificationLossDurationValidation(t *testing.T) {
	cfg := config{NotificationLossAfter: "2s"}
	if err := cfg.validateRuntime(); err == nil {
		t.Fatal("unsafe short notification debounce accepted")
	}
	cfg = config{}
	if err := cfg.validateRuntime(); err != nil || cfg.runtime.notificationLossAfter != 20*time.Second {
		t.Fatalf("default notification debounce: %s %v", cfg.runtime.notificationLossAfter, err)
	}
}
