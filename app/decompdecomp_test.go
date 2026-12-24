package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestDecompdecompCatalogueEntryNeedsReviewedRepository(t *testing.T) {
	p, ok := ddApply(Project{Repo: "ensapra/champions-of-norrath", AIPolicy: "welcomes", Template: "anything", SHA1: "other"})
	if !ok || p.Template != ddTemplate || p.SHA1 != ddRepos["ensapra/champions-of-norrath"] {
		t.Fatalf("reviewed save was not applied: %+v", p)
	}
	if _, ok := ddApply(Project{Repo: "somebody/else", Template: ddTemplate}); ok {
		t.Fatal("an unreviewed repository must not get this adapter")
	}
	if projectAvailable(Project{Repo: "somebody/else", Template: ddTemplate, Supported: true}) {
		t.Fatal("a catalogue entry must not enable the adapter by itself")
	}
	if p, _ := ddApply(Project{Repo: "ensapra/champions-of-norrath", AIPolicy: "unknown"}); p.Supported {
		t.Fatal("unconfirmed AI policy must stay unsupported")
	}
}

func TestClaudeIsolationUsesOnlyFlagsTheCLIHas(t *testing.T) {
	got := isolationFlags("  --safe-mode                 Start\n  --setting-sources <s>  x\n")
	want := []string{"--safe-mode", "--setting-sources", ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

// The helper's replies are decoded into structs: a flag must not share a name with a count.
func TestDecompdecompReplyKeysDoNotClash(t *testing.T) {
	var rec struct {
		Done bool `json:"done"`
		ddTotals
	}
	if err := json.Unmarshal([]byte(`{"done":true,"total":3,"matched":2,"open":1,"total_bytes":8,"matched_bytes":4}`), &rec); err != nil {
		t.Fatal(err)
	}
	if !rec.Done || rec.Matched != 2 {
		t.Fatalf("%+v", rec)
	}
}
