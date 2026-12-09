//go:build !ps5 || !freebsd

package main

func sendPS5Notification(string) (int, error) { return 0, nil }
