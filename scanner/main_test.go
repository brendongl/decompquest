package main

import "testing"

func TestDTKInputSHAPrefersRetailConfigHash(t *testing.T) {
	retail := "7cba77aa496eb0fc5ffec60efd9680aa9635d679"
	built := "540bed0b54c94c6fc63e94b6db20ec927cc66b53"
	got := dtkInputSHA("hash: "+retail+"\nclean_extab: true\n", built+"  build/GUNE5D/main.dol\n")
	if got != retail {
		t.Fatalf("got %q, want retail hash %q", got, retail)
	}
}

func TestDTKRevisionFromReadme(t *testing.T) {
	sha := "7cba77aa496eb0fc5ffec60efd9680aa9635d679"
	readme := "| Rev 1 (USA) | `GUNE5D` | `" + sha + "` |\n"
	if got := dtkRevision(readme, "GUNE5D", sha); got != "1" {
		t.Fatalf("got revision %q, want 1", got)
	}
}

func TestOnlyRetailMainDOLIsDirectlyUsable(t *testing.T) {
	for path, want := range map[string]bool{
		"orig/GAME/sys/main.dol":            true,
		"build/GAME/orig/main_sections.dol": false,
		"orig/GAME/sys/other.dol":           false,
	} {
		got := isRetailMainDOL(path)
		if got != want {
			t.Fatalf("path %q usable=%v, want %v", path, got, want)
		}
	}
}

func TestGitHubRepoURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/owner/repo":           "owner/repo",
		"https://github.com/owner/repo.git/":      "owner/repo",
		"http://github.com/owner/repo":            "",
		"https://github.com/owner/repo/tree/main": "",
		"https://example.com/owner/repo":          "",
	} {
		if got := githubRepoURL(raw); got != want {
			t.Fatalf("githubRepoURL(%q)=%q, want %q", raw, got, want)
		}
	}
}

func TestClassifyAlreadyAIAssisted(t *testing.T) {
	tests := []string{
		"All code added since the fork was written with the help of AI tools (Anthropic's Claude).",
		"LLMs were leveraged for refinement and translation of the output.",
		"Work uses a multi-agent workflow with independent verifier agents.",
	}
	for _, sentence := range tests {
		p := classify("owner/repo", map[string]string{"README.md": sentence}, nil)
		if p.Kind != "assisted" {
			t.Fatalf("classify(%q)=%q, want assisted", sentence, p.Kind)
		}
	}
}

func TestGenericAgentSafetyRuleIsNotAProjectAIBan(t *testing.T) {
	docs := map[string]string{
		"AGENTS.md": "AI agents are used for this work. Do not contribute AI-generated code to projects that forbid it. No AI co-author trailers.",
	}
	p := classify("owner/repo", docs, []string{"AGENTS.md"})
	if p.Kind != "assisted" {
		t.Fatalf("classify()=%q (%v), want assisted", p.Kind, p.Bans)
	}
}
