package main

import "testing"

func TestWrongGameVersionNamesDiscRevision(t *testing.T) {
	p := Project{Region: "USA", Version: "GUNE5D", Revision: "1"}
	title, got := wrongGameVersion(p, "GUNE5D", 0)
	want := "This is not the exact game version this project uses. This project needs the USA Rev 1 copy (GUNE5D). The file you chose is GUNE5D Rev 0. Choose the USA Rev 1 copy (GUNE5D) and try again."
	if title != "Wrong game version" || got != want {
		t.Fatalf("got %q / %q, want Wrong game version / %q", title, got, want)
	}
}
