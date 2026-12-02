package main

import "testing"

func TestNormalizeTimeFormat(t *testing.T) {
	for _, input := range []string{"", "24h", "12h", "invalid"} {
		want := "24h"
		if input == "12h" {
			want = "12h"
		}
		if got := normalizeTimeFormat(input); got != want {
			t.Fatalf("%q: got %q, want %q", input, got, want)
		}
	}
}
