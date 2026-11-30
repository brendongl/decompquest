//go:build !windows && !linux

package main

func runTray(url string) { select {} }
