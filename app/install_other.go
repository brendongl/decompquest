//go:build !windows

package main

import "os/exec"

// Only Windows installs itself; Linux and Docker run from wherever the user put the file.
func desktopInstall() bool               { return false }
func desktopUninstall(bool)              {}
func requestAppWindow(int) bool          { return false }
func watchAppWindowRequests(int, string) {}
func trackAppBrowser(*exec.Cmd)          {}
func focusAppWindow() bool               { return false }
func closeAppWindow()                    {}
func updateWindowOpen() *bool            { return nil }
func fileBusy(error) bool                { return false }
func smartAppControlOn() bool            { return false }
func windowsDrives() []string            { return nil }
