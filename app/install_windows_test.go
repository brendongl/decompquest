package main

import "testing"

func TestRepeatedDashboardReopen(t *testing.T) {
	// More lookups than Windows Go can register callbacks. This process has
	// launched no browser, so even a real dashboard must be left alone.
	for i := 0; i < 2500; i++ {
		if focusAppWindow(true) {
			t.Fatal("reopen claimed another instance's window")
		}
	}
}
