package main

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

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

func TestReviewedAdapterMetadataStaysDisabledForOlderClients(t *testing.T) {
	for _, repo := range []string{"Harskov/stretch-panic-usa", "Teraunce/Gex64Decomp"} {
		r, ok := recipes.Lookup(repo)
		if !ok {
			t.Fatalf("missing reviewed recipe for %s", repo)
		}
		p := Project{Repo: repo, AIPolicy: "assisted", Template: "dtk", Supported: true, SHA1: "untrusted", Gate: "untrusted command", Revision: "unverified"}
		applyReviewedCatalogueDetails(&p)
		if p.Supported || p.Template != r.ID || p.DolPath != r.Input || p.SHA1 != r.InputSHA1 || p.Report != r.Report || p.Version != r.Version || p.Console != r.Console || p.Region != r.Region {
			t.Fatalf("unsafe or unpinned public recipe metadata: %+v", p)
		}
		if p.Gate != "" || p.Revision != "" || !strings.Contains(p.SupportNote, "clean build") || !strings.Contains(p.SupportNote, "Update the app") {
			t.Fatalf("recipe did not clear untrusted fields or explain prerequisites: %+v", p)
		}
		before := p
		applyReviewedCatalogueDetails(&p)
		if !reflect.DeepEqual(p, before) {
			t.Fatal("catalogue correction is not idempotent")
		}
	}
}

func TestOtherRepositoryLinkIsNotPositiveAIPolicy(t *testing.T) {
	foreign := "## Extra research [Teraunce's AI-Assisted decompilation](https://github.com/Teraunce/Gex64Decomp/tree/master): may prove fruitful for trying to connect different functions together based on analyzing the game"
	if p := classify("MatBourgon/Gex64Decomp", map[string]string{"README.md": foreign}, nil); p.Kind != "none" {
		t.Fatalf("inherited another repository's policy: %+v", p)
	}
	for _, text := range []string{
		"See [a project where AI contributions are welcome](https://github.com/other/project).",
		"See [source built using Claude](https://github.com/other/project/tree/main).",
	} {
		if p := classify("owner/project", map[string]string{"README.md": text}, nil); p.Kind != "none" {
			t.Fatalf("foreign link became local permission: %+v", p)
		}
	}
	for text, want := range map[string]string{
		"Our project was built using AI. See [their AI-assisted fork](https://github.com/other/project).":     "assisted",
		"AI-assisted contributions are welcome. See [their work](https://github.com/other/project).":          "welcomes",
		"[Our AI-assisted source](https://github.com/owner/project/tree/main) was built using Claude.":        "assisted",
		"We do not accept AI-generated code, including from [other forks](https://github.com/other/project).": "banned",
	} {
		if p := classify("owner/project", map[string]string{"README.md": text}, nil); p.Kind != want {
			t.Fatalf("lost real project policy %q: %+v", want, p)
		}
	}
}

func TestReviewedGexForkHasOwnPolicyAndNeverOverridesBan(t *testing.T) {
	if p := classify("Teraunce/Gex64Decomp", nil, nil); p.Kind != "assisted" || p.Evidence != gexForkAIEvidence {
		t.Fatalf("missing reviewed fork evidence: %+v", p)
	}
	if p := classify("Teraunce/Gex64Decomp", map[string]string{"CONTRIBUTING.md": "We do not accept AI-generated code."}, nil); p.Kind != "banned" {
		t.Fatalf("historical evidence overrode current explicit ban: %+v", p)
	}
	found := false
	for _, seed := range seeds {
		found = found || seed == "Teraunce/Gex64Decomp"
	}
	if !found {
		t.Fatal("reviewed fork would be skipped by the scanner's fork gate")
	}
}

func TestReviewedCatalogueDoesNotOverrideMissingOrBannedAIPolicy(t *testing.T) {
	for _, policy := range []string{"", "none", "banned", "welcomes-unverified"} {
		p := Project{Repo: "Harskov/stretch-panic-usa", AIPolicy: policy, SupportNote: "policy unresolved"}
		before := p
		applyReviewedCatalogueDetails(&p)
		if !reflect.DeepEqual(p, before) {
			t.Fatalf("recipe overrode %q policy: %+v", policy, p)
		}
	}
	unknown := Project{Repo: "some-other/stretch-panic-usa", AIPolicy: "assisted", SupportNote: "unreviewed"}
	before := unknown
	applyReviewedCatalogueDetails(&unknown)
	if !reflect.DeepEqual(before, unknown) {
		t.Fatal("review attached to unreviewed fork")
	}
	banned := Project{Repo: "MatBourgon/Gex64Decomp", AIPolicy: "banned", AIEvidence: "Explicitly prohibited", SupportNote: "Do not contribute AI code"}
	before = banned
	applyReviewedCatalogueDetails(&banned)
	if !reflect.DeepEqual(before, banned) {
		t.Fatal("replaced explicit prohibition with uncertainty")
	}
}

func TestXboxClassificationAndSpecificBlockers(t *testing.T) {
	for _, platform := range []string{"xbox360", "x360", "xenon"} {
		if got := platformName(platform); got != "Xbox 360" {
			t.Fatalf("%s => %s", platform, got)
		}
	}
	for _, description := range []string{"Xbox 360 matching decompilation", "Xbox360 matching decompilation", "X360 matching decompilation"} {
		if got := guessConsole(repoInfo{Description: description}, "", ""); got != "Xbox 360" {
			t.Fatalf("%s => %s", description, got)
		}
	}
	if got := guessConsole(repoInfo{Description: "original Xbox matching decompilation"}, "", ""); got != "Xbox" {
		t.Fatal("original Xbox incorrectly reclassified", got)
	}
	for repo, detail := range map[string]string{
		"matty45/Crackdown2-Decomp":       "XDK 9328",
		"g-guthrie/topspin4-decomp":       "individual compiled objects",
		"freeqaz/rb3-xenon":               "native-build checks",
		"surreptitiousresearch/halocea":   "research reference",
		"scarface-decomp/scarface_decomp": "mainly targets PC",
	} {
		p := Project{Repo: repo, AIPolicy: "assisted", Supported: true}
		applyReviewedCatalogueDetails(&p)
		if p.Supported || !strings.Contains(p.SupportNote, detail) {
			t.Fatalf("unreviewed workflow enabled or missing concrete reason: %+v", p)
		}
		if repo != "scarface-decomp/scarface_decomp" && p.Console != "Xbox 360" {
			t.Fatalf("wrong platform for %s: %s", repo, p.Console)
		}
	}
}

func TestCommittedCatalogueReviewedDetailsAndMirror(t *testing.T) {
	public, err := os.ReadFile("../registry/projects.json")
	if err != nil {
		t.Fatal(err)
	}
	embedded, err := os.ReadFile("../app/projects.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(public, embedded) {
		t.Fatal("public and embedded catalogues differ")
	}
	var catalogue []Project
	if err := json.Unmarshal(public, &catalogue); err != nil {
		t.Fatal(err)
	}
	for _, p := range catalogue {
		want := p
		applyReviewedCatalogueDetails(&want)
		if !reflect.DeepEqual(p, want) {
			t.Errorf("catalogue %s lacks reviewed correction", p.Repo)
		}
		if p.Supported && p.Template != "dtk" {
			t.Errorf("old clients would incorrectly enable new template %s", p.Repo)
		}
	}
}

func TestDecompdecompSaveKeepsReviewedIdentity(t *testing.T) {
	p := Project{Repo: "ensapra/champions-of-norrath", AIPolicy: "assisted", Supported: true}
	applyReviewedCatalogueDetails(&p)
	if p.Template != "decompdecomp" || p.Supported || p.SHA1 != "89fc400cf533d3eacca4264c8c315ad30d9fd735" {
		t.Fatalf("older clients must not be offered this adapter: %+v", p)
	}
}

func TestKnownNamesReplaceUnclearOnes(t *testing.T) {
	if got := gameName(repoInfo{FullName: "Grien25/SDWiiDecomp"}, "decomp-toolkit Project Template"); got != "Spider-Man: Shattered Dimensions" {
		t.Fatalf("got %q", got)
	}
}
