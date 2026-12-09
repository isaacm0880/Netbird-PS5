//go:build !ps5 || !freebsd

package main

func sendPS5Notification(string) error { return nil }
