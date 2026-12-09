package main

import "testing"

func TestTCPRoundTripRepeated(t *testing.T) {
	for i := 0; i < 100; i++ {
		clientErr, serverErr := tcpRoundTrip()
		if clientErr != nil || serverErr != nil {
			t.Fatalf("iteration %d: client=%v server=%v", i+1, clientErr, serverErr)
		}
	}
}
