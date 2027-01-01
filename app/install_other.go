//go:build !windows

package main

// Only Windows installs itself; Linux and Docker run from wherever the user put the file.
func desktopInstall() bool              { return false }
func desktopUninstall(bool)             {}
func listenForReopen(int, string)       {}
func reopenDashboard(_ int, url string) { openAppWindow(url) }
func focusAppWindow(bool) bool          { return false }
func updateDashboardOpen() *bool        { return nil }
func closeAppWindow()                   {}
func fileBusy(error) bool               { return false }
func smartAppControlOn() bool           { return false }
func windowsDrives() []string           { return nil }
