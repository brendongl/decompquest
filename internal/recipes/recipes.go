// Package recipes contains reviewed build identities, not commands supplied by
// the downloaded catalogue. Updating a recipe requires an application release.
package recipes

import "strings"

type Recipe struct {
	ID, Repo, Commit, Console, Version, Region   string
	Input, InputSHA1, Report, Output, OutputSHA1 string
	PolicyVerified                               bool
}

var known = []Recipe{
	{
		ID: "ps2-stretch-panic", Repo: "Harskov/stretch-panic-usa",
		PolicyVerified: true,
		Commit:         "c15ef04dd7e702d4c1dfb7b31e2a1f75d7208684",
		Console:        "PS2", Version: "SLUS_201.82", Region: "USA",
		Input: "orig/SLUS_201.82/SLUS_201.82", InputSHA1: "0a330e76424b7254e4096d8809b2a927603d3581",
		Report: "build/report.json", Output: "build/SLUS_201.82.image",
		OutputSHA1: "c9045c8f704e9ce82815f1af4e3a2a9b819f9d52",
	},
	{
		ID: "n64-gex", Repo: "Teraunce/Gex64Decomp", PolicyVerified: true,
		Commit:  "2d4084ed8dc7fe887c89884cea0a91970eee979e",
		Console: "N64", Version: "US", Region: "USA",
		Input: "gex64.z64", InputSHA1: "16042cd0dfa5439ca436f1bf05ebfb7e9f730cda",
		Report: "build/report.json", Output: "rom.z64",
		OutputSHA1: "16042cd0dfa5439ca436f1bf05ebfb7e9f730cda",
	},
}

func Lookup(repo string) (Recipe, bool) {
	for _, r := range known {
		if strings.EqualFold(repo, r.Repo) {
			return r, true
		}
	}
	return Recipe{}, false
}

func (r Recipe) HostSupported(goos, arch string) bool { return goos == "linux" && arch == "amd64" }

// Generated files are never accepted from an agent. The verifier regenerates
// them in a fresh tree from the pinned source and the verified original input.
func (r Recipe) Generated(rel string) bool {
	if strings.HasPrefix(rel, "asm/") {
		return true
	}
	if r.ID == "ps2-stretch-panic" {
		return rel == "tools/wibo" || rel == "tools/objdiff-cli" ||
			strings.HasPrefix(rel, "tools/compilers/") || strings.HasPrefix(rel, "tools/binutils/") ||
			strings.HasPrefix(rel, "tools/mwccgap/")
	}
	if r.ID == "n64-gex" {
		return strings.HasPrefix(rel, "assets/") || rel == "gexenterthegecko.ld" || rel == "gexenterthegecko.map" ||
			rel == "rom.elf" || rel == "undefined_funcs_auto.txt" || rel == "undefined_syms_auto.txt"
	}
	return false
}
