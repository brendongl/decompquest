package main

// What the check tells the AI besides a percentage: which instructions of its own compiled function
// still differ from the game's. Both object files are read by the same disassembler, so the two
// listings have the same form. The app still decides by itself whether a function matches; this is
// only a hint for the next try.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

const (
	diffMaxLines   = 160      // what one check may add to the AI's reading
	diffMaxCompare = 16 << 20 // cells of the comparison table; larger functions are left out
	diffContext    = 2        // matching lines shown around a difference
	diffMaxNames   = 12
	diffTimeout    = time.Minute
)

type asmLine struct {
	text   string // as shown
	key    string // as compared: without jump labels and names the tools made up
	loose  string // the same without the name of any data it uses
	label  string // the jump label it goes to, if any
	symbol string // the made-up data name it uses, if any
}

var (
	asmComment  = regexp.MustCompile(`/\*.*?\*/`)
	asmLabelDef = regexp.MustCompile(`^(\.L_\w+):`)
	asmLabelUse = regexp.MustCompile(`\.L_\w+`)
	// lbl_80330A28 is the splitter's name for data without one; "@123" and ...bss.0 are the compiler's.
	// dacp$229 is a static variable inside a function; the compiler picks the number.
	asmStatic = regexp.MustCompile(`\$[0-9]+`)
	asmData   = regexp.MustCompile(`("[^"]*"|[^\s,"]+)@(ha|h|l|sda21|sda2)\b`)
	asmMadeUp = regexp.MustCompile(`\b(?:lbl|jumptable)_[0-9A-Fa-f]+\w*|"@[0-9]+"|@[0-9]+\b|\.\.\.\w+\.[0-9]+`)
)

// asmLines reads the instructions of one function from its listing, and where its jump labels point.
func asmLines(listing string) ([]asmLine, map[string]int) {
	var out []asmLine
	labels := map[string]int{}
	for _, line := range strings.Split(listing, "\n") {
		line = strings.TrimSpace(asmComment.ReplaceAllString(line, ""))
		if strings.HasPrefix(line, ".endfn") {
			break // the data blocks that follow are not compared
		}
		if m := asmLabelDef.FindStringSubmatch(line); m != nil {
			labels[m[1]] = len(out)
			continue
		}
		if line == "" || strings.HasPrefix(line, ".fn ") || strings.HasPrefix(line, ".sym ") || strings.HasPrefix(line, "#") {
			continue
		}
		text := strings.Join(strings.Fields(line), " ")
		key := asmStatic.ReplaceAllString(asmMadeUp.ReplaceAllString(asmLabelUse.ReplaceAllString(text, ".L"), "~"), "$$")
		out = append(out, asmLine{
			text:   text,
			key:    key,
			loose:  asmData.ReplaceAllString(key, "~@$2"),
			label:  asmLabelUse.FindString(text),
			symbol: asmMadeUp.FindString(text),
		})
	}
	for i := range out {
		if at, ok := labels[out[i].label]; ok {
			out[i].text = strings.Replace(out[i].text, out[i].label, fmt.Sprintf("0x%X", at*4), 1)
		}
	}
	return out, labels
}

// sameLine compares an instruction of the game with one of ours. Data the project has not named yet has a
// splitter's name on the game's side, and then any name on ours is fine. So is the start of a whole section,
// which the compiler uses for the first thing in it.
func sameLine(game, ours asmLine) bool {
	return game.key == ours.key || game.loose == ours.loose &&
		(splitterName(game.symbol) || strings.HasPrefix(game.symbol, "...") || strings.HasPrefix(ours.symbol, "..."))
}

func splitterName(s string) bool {
	return strings.HasPrefix(s, "lbl_") || strings.HasPrefix(s, "jumptable_")
}

// alignLines pairs equal lines of both listings, in order. It returns, for each line of a, its line in b or -1.
func alignLines(a, b []asmLine) []int {
	pair := make([]int, len(a))
	for i := range pair {
		pair[i] = -1
	}
	start, endA, endB := 0, len(a), len(b)
	for start < endA && start < endB && sameLine(a[start], b[start]) {
		pair[start] = start
		start++
	}
	for endA > start && endB > start && sameLine(a[endA-1], b[endB-1]) {
		endA, endB = endA-1, endB-1
		pair[endA] = endB
	}
	n, m := endA-start, endB-start
	if n == 0 || m == 0 {
		return pair
	}
	width := m + 1
	best := make([]int32, (n+1)*width)
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if sameLine(a[start+i], b[start+j]) {
				best[i*width+j] = best[(i+1)*width+j+1] + 1
			} else {
				best[i*width+j] = max(best[(i+1)*width+j], best[i*width+j+1])
			}
		}
	}
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case sameLine(a[start+i], b[start+j]):
			pair[start+i] = start + j
			i, j = i+1, j+1
		case best[(i+1)*width+j] >= best[i*width+j+1]:
			i++
		default:
			j++
		}
	}
	return pair
}

// sameSpot says whether line at of ours lies where line to of the game does, between the same matching lines.
func sameSpot(pair []int, lenB, to, at int) bool {
	before, after := -1, lenB
	for i := to - 1; i >= 0; i-- {
		if pair[i] >= 0 {
			before = pair[i]
			break
		}
	}
	for i := to; i < len(pair); i++ {
		if pair[i] >= 0 {
			after = pair[i]
			break
		}
	}
	return before < at && at <= after
}

// listingDifference compares the game's listing of a function with the AI's.
func listingDifference(game, ours string) string {
	a, labelsA := asmLines(game)
	b, labelsB := asmLines(ours)
	if len(a) == 0 || len(b) == 0 || len(a)*len(b) > diffMaxCompare {
		return ""
	}
	pair := alignLines(a, b)
	same := func(i int) bool {
		j := pair[i]
		if j < 0 {
			return false
		}
		if to, ok := labelsA[a[i].label]; ok { // the same jump, but does it go to the same place?
			at, ok := labelsB[b[j].label]
			if !ok || !sameSpot(pair, len(b), to, at) {
				return false
			}
		}
		// Two names from the splitter stand for two addresses in the game.
		x, y := a[i].symbol, b[j].symbol
		return x == y || !splitterName(x) || !splitterName(y)
	}
	type row struct {
		mark string
		at   int
		text string
	}
	var rows []row
	wrong, j := 0, 0
	for i := range a {
		if pair[i] >= 0 {
			for ; j < pair[i]; j++ {
				rows = append(rows, row{"+", j, b[j].text})
				wrong++
			}
		}
		if same(i) {
			rows = append(rows, row{" ", i, a[i].text})
			j++
			continue
		}
		rows = append(rows, row{"-", i, a[i].text})
		wrong++
		if pair[i] >= 0 {
			rows = append(rows, row{"+", j, b[j].text})
			j++
		}
	}
	for ; j < len(b); j++ {
		rows = append(rows, row{"+", j, b[j].text})
		wrong++
	}
	if wrong == 0 {
		var out strings.Builder
		out.WriteString("Every instruction matches the game's. What still differs is a name or the data the function uses, such as the value of a constant.\n")
		seen := map[string]bool{}
		for i := range a { // where to look: each pair of names once
			x, y := a[i], b[pair[i]]
			if names := x.symbol + "|" + y.symbol; x.symbol != y.symbol && !seen[names] && len(seen) < diffMaxNames {
				seen[names] = true
				fmt.Fprintf(&out, "- %4X  %s\n+ %4X  %s\n", i*4, x.text, pair[i]*4, y.text)
			}
		}
		return out.String()
	}
	show := make([]bool, len(rows))
	for i, r := range rows {
		if r.mark == " " {
			continue
		}
		for k := max(0, i-diffContext); k <= min(len(rows)-1, i+diffContext); k++ {
			show[k] = true
		}
	}
	var out strings.Builder
	fmt.Fprintf(&out, "The game has %d instructions, your version has %d. Lines with - are the game's, lines with + are yours, the others match:\n", len(a), len(b))
	lines, left := 0, 0
	for i, r := range rows {
		switch {
		case lines >= diffMaxLines:
			if r.mark != " " {
				left++
			}
		case show[i]:
			fmt.Fprintf(&out, "%s %4X  %s\n", r.mark, r.at*4, r.text)
			lines++
		case i > 0 && show[i-1]:
			out.WriteString("  ...\n")
			lines++
		}
	}
	if left > 0 {
		fmt.Fprintf(&out, "(%d more lines differ further down. Fix these first.)\n", left)
	}
	return out.String()
}

// unitObjects finds the two object files of a unit: the game's and the one just compiled.
func unitObjects(verify, unit string) (game, ours string) {
	b, err := os.ReadFile(filepath.Join(verify, "objdiff.json"))
	if err != nil {
		return "", ""
	}
	var list struct {
		Units []struct {
			Name   string `json:"name"`
			Target string `json:"target_path"`
			Base   string `json:"base_path"`
		} `json:"units"`
	}
	if json.Unmarshal(b, &list) != nil {
		return "", ""
	}
	inside := func(rel string) string {
		rel = filepath.FromSlash(rel)
		if !filepath.IsLocal(rel) {
			return ""
		}
		return filepath.Join(verify, rel)
	}
	for _, u := range list.Units {
		if u.Name == unit {
			return inside(u.Target), inside(u.Base)
		}
	}
	return "", ""
}

// listingTool is a disassembler that is already here. A check never downloads one.
func listingTool(p Project) string {
	for _, tool := range []string{filepath.Join(toolsDir(), "bin", exe("dtk")), filepath.Join(verifyDir(p.ID), "build", "tools", exe("dtk"))} {
		if fileExists(tool) {
			return tool
		}
	}
	return ""
}

// compiledDifference says which instructions still differ after a build in the app's own copy.
// It stays empty when it cannot tell; the percentage is then all there is, as before.
func compiledDifference(ctx context.Context, p Project, t FnInfo) string {
	if _, adapted := recipes.Lookup(p.Repo); adapted || isDD(p) {
		return ""
	}
	game, ours := unitObjects(verifyDir(p.ID), t.Unit)
	if game == "" || ours == "" {
		return ""
	}
	dtk := listingTool(p)
	if dtk == "" {
		return ""
	}
	dir, err := os.MkdirTemp("", "decompquest-listing-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, diffTimeout)
	defer cancel()
	listing := func(object, name string) string {
		out := filepath.Join(dir, name)
		if _, err := runCaptured(limitedCmd(ctx, dir, nil, dtk, "elf", "disasm", object, out)); err != nil {
			return ""
		}
		b, err := os.ReadFile(out)
		if err != nil {
			return ""
		}
		return functionListing(string(b), t.Name)
	}
	return listingDifference(listing(game, "game.s"), listing(ours, "ours.s"))
}
