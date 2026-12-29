// Package projcheck works out what a decompilation repository is from its public files: which game, console and
// version, what its own documents say about AI help, how it is built and whether it holds game files. It only
// reads. The scanner, the hourly listing job and the public service all use it, so they agree.
package projcheck

import (
	"fmt"
	"hash/fnv"
	"html"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type Repo struct {
	FullName      string   `json:"full_name"`
	DefaultBranch string   `json:"default_branch"`
	Description   string   `json:"description"`
	Topics        []string `json:"topics"`
	Fork          bool     `json:"fork"`
	Archived      bool     `json:"archived"`
	Stars         int      `json:"stargazers_count"`
	PushedAt      string   `json:"pushed_at"`
	ID            int64    `json:"id"`
	Private       bool     `json:"private"`
	License       struct {
		SPDX string `json:"spdx_id"`
	} `json:"license"`
}

// ---------- AI policy ----------

var (
	aiTerm = regexp.MustCompile(`(?i)(\bAI\b|\bA\.I\.|\bLLMs?\b|large language models?|\blanguage models?\b|chat ?gpt|\bcopilot\b|\bclaude\b|\bgemini\b|\bcodex\b|\bcursor\b|generative|machine[- ]generated|\bai[- ](generated|assisted|written|tools?|agents?)\b|\bagents?\b|\bvibe[- ]?cod)`)
	// a sentence that refuses AI work
	aiNeg          = regexp.MustCompile(`(?i)(\bnot\s+(be\s+)?(accept|allow|permit|welcome|tolerat|consider|merg)\w*|\b(won't|will not|do not|don't|does not|cannot|can't|shall not|must not)\s+(be\s+)?(accept|allow|merge|take|review|use|submit|contribut)\w*|\bprohibit\w*|\bban(ned|s)?\b|\bforbid\w*|\bdisallow\w*|not permitted|\breject\w*|\bclosed?\s+(without|immediately)|\bno\s+(ai|llm|chatgpt|copilot|machine)\b|\brefus\w*|\b(never|please don't|please do not)\s+(use|submit|send|contribut)\w*|zero[- ]tolerance|\bnot (okay|ok|fine|welcome)\b)`)
	aiYes          = regexp.MustCompile(`(?i)\b(welcome[sd]?|allowed|accepted|encouraged|permitted|fine to|ok to|okay to|happy to (accept|take|review)|feel free to use|ai[- ]first)\b`)
	aiWithout      = regexp.MustCompile(`(?i)\bwithout\b.{0,40}\b(ai|llms?|claude|chat ?gpt|codex|copilot)\b`)
	aiUsed         = regexp.MustCompile(`(?i)(\b(ai|llms?|claude|chat ?gpt|codex|copilot)\b.{0,100}\b(used|leveraged|helped|generated|wrote|written|created|built|assisted)\b|\b(written|created|built|made|generated|ported|decompiled)\b.{0,100}\b(with|using|by)\b.{0,40}\b(ai|llms?|claude|chat ?gpt|codex|copilot)\b|\bmulti-agent workflow\b)`)
	notAProjectBan = regexp.MustCompile(`(?i)(projects? that forbid it|repositories? that (forbid|ban|disallow)|no ai co-?author trailers?|no ai output is trusted on its own|no ai (is|was) involved in (merging|the merge))`)
	// terms that name AI unambiguously (bare "agent"/"cursor"/"codex" alone is not enough for a welcome)
	aiStrong = regexp.MustCompile(`(?i)(\bAI\b|\bLLMs?\b|language models?|chat ?gpt|\bcopilot\b|\bclaude\b|machine[- ]generated|\bai[- ]\w+)`)
	// "AI" that means the game's own AI (enemy AI, AI-controlled Kirby), or app features that need no AI key
	gameAI           = regexp.MustCompile(`(?i)\b(enemy|enemies|cpu|npc|opponent|computer|boss|actor|game|racer|kart|ally|partner)\s+AI\b|\bAI[- ](controlled|players?|opponents?|routines?|logic|behaviou?rs?|states?|scripts?|drivers?|racers?|characters?|partners?|kirby|code paths?|difficulty|tables?|key|api key)\b|\bno AI (key|api key|needed)\b|\bneeds no AI\b`)
	sentEnd          = regexp.MustCompile(`[.!?]+(\s+|$)`)
	listItem         = regexp.MustCompile(`^\s*([-*+]|\d+[.)])\s+`)
	githubPolicyLink = regexp.MustCompile(`\[[^\]]*\]\(https://github\.com/[^)\s]+\)`)
)

func Sentences(text string) []string {
	var out []string
	for _, para := range regexp.MustCompile(`\n\s*\n`).Split(text, -1) {
		var chunks []string
		cur := ""
		for _, ln := range strings.Split(para, "\n") {
			if listItem.MatchString(ln) || strings.HasPrefix(strings.TrimSpace(ln), "#") || strings.HasPrefix(strings.TrimSpace(ln), "|") {
				if strings.TrimSpace(cur) != "" {
					chunks = append(chunks, cur)
				}
				cur = ln
				continue
			}
			cur += " " + ln
		}
		if strings.TrimSpace(cur) != "" {
			chunks = append(chunks, cur)
		}
		for _, c := range chunks {
			for _, s := range sentEnd.Split(c, -1) {
				s = strings.Join(strings.Fields(s), " ")
				if s != "" {
					out = append(out, s)
				}
			}
		}
	}
	return out
}

func Clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.TrimSpace(s[:n]) + "…"
}

type Policy struct {
	Kind     string // welcomes | assisted | banned | none
	Evidence string
	Bans     []string // every refusing sentence (for the log)
}

const norrathAIEvidence = "README.md: \"AI agents have worked on the decompilation; C attempts are kept as matches only when they pass decompdecomp's byte-for-byte comparison.\""

const GexForkAIEvidence = "The fork author's commit f551c66706fab742625ec1049588e211544d82d9 explicitly identifies their own reconstruction as made using Claude and Ghidra: https://github.com/Teraunce/Gex64Decomp/commit/f551c66706fab742625ec1049588e211544d82d9"

func Classify(repo string, docs map[string]string, agentFiles []string) Policy {
	var p Policy
	var welcome string
	var assisted string
	names := make([]string, 0, len(docs))
	for n := range docs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, s := range Sentences(docs[n]) {
			s = gameAI.ReplaceAllString(mdEmph.ReplaceAllString(s, ""), "")
			if !aiTerm.MatchString(s) {
				continue
			}
			if aiNeg.MatchString(s) {
				if aiStrong.MatchString(s) && !notAProjectBan.MatchString(s) && !overridden(repo, s) {
					p.Bans = append(p.Bans, fmt.Sprintf("%s: %q", n, Clip(s, 240)))
				}
				continue
			}
			// A label such as "Other author's AI-assisted fork" is evidence
			// about that other repository, not this project's contribution
			// policy. Keep bans above conservative; only positive evidence is
			// stripped of foreign GitHub link labels.
			claim := githubPolicyLink.ReplaceAllStringFunc(s, func(link string) string {
				i := strings.LastIndex(link, "](https://")
				if i < 0 {
					return link
				}
				u, err := url.Parse(link[i+2 : len(link)-1])
				if err != nil {
					return ""
				}
				parts := strings.Split(strings.Trim(u.Path, "/"), "/")
				if len(parts) >= 2 && strings.EqualFold(parts[0]+"/"+strings.TrimSuffix(parts[1], ".git"), repo) {
					return link
				}
				return ""
			})
			if welcome == "" && aiStrong.MatchString(claim) && aiYes.MatchString(claim) {
				welcome = fmt.Sprintf("%s: %q", n, Clip(s, 280))
			}
			if assisted == "" && aiUsed.MatchString(claim) && !aiWithout.MatchString(claim) {
				assisted = fmt.Sprintf("%s: %q", n, Clip(s, 280))
			}
		}
	}
	switch {
	case len(p.Bans) > 0:
		p.Kind, p.Evidence = "banned", p.Bans[0]
	case welcome != "":
		p.Kind, p.Evidence = "welcomes", welcome
	case strings.EqualFold(repo, "Teraunce/Gex64Decomp"):
		// Primary evidence belongs to this exact fork; its parent merely
		// linking here is not equivalent. A live explicit ban above wins.
		p.Kind, p.Evidence = "assisted", GexForkAIEvidence
	case strings.EqualFold(repo, "ensapra/champions-of-norrath"):
		// Reviewed: the README says AI agents did this work. A live explicit ban above wins.
		p.Kind, p.Evidence = "assisted", norrathAIEvidence
	case len(agentFiles) > 0:
		p.Kind, p.Evidence = "assisted", "Repo includes AI agent briefs: "+strings.Join(agentFiles, ", ")
	case assisted != "":
		p.Kind, p.Evidence = "assisted", assisted
	default:
		p.Kind = "none"
	}
	return p
}

// overrides: Sentences flagged as refusals that were checked by hand and are not refusals of AI work.
// key = repo (lowercase), value = substrings of the false-positive sentences.
var notBans = map[string][]string{
	"rodoly/harvestmoonsnesdecomp":    {"If you don't like that it was made with AI's help"},
	"scarface-decomp/scarface_decomp": {"with no AI, the portal compiles"},
	"druthulu/bfm-decomp":             {"no AI trailers"},
	"n0zom1z0/th08":                   {"mermaid flowchart"},
	"mudcrab-team/skyrim_decomp":      {"states no model or no AI is charted"},
}

func overridden(repo, sentence string) bool {
	for _, sub := range notBans[strings.ToLower(repo)] {
		if strings.Contains(sentence, sub) {
			return true
		}
	}
	return false
}

var shaRe = regexp.MustCompile(`(?m)^([0-9a-fA-F]{40})\b`)

var (
	versionsRe    = regexp.MustCompile(`(?s)VERSIONS\s*=\s*\[(.*?)\]`)
	quotedRe      = regexp.MustCompile(`"([A-Za-z0-9_]+)"`)
	defIndexRe    = regexp.MustCompile(`DEFAULT_VERSION\s*=\s*VERSIONS\.index\(\s*"([A-Za-z0-9_]+)"\s*\)`)
	defNumRe      = regexp.MustCompile(`DEFAULT_VERSION\s*=\s*(\d+)`)
	yamlObjRe     = regexp.MustCompile(`(?m)^object:\s*"?([^"\s#]+)"?`)
	yamlBaseRe    = regexp.MustCompile(`(?m)^object_base:\s*"?([^"\s#]+)"?`)
	yamlHashRe    = regexp.MustCompile(`(?m)^hash:\s*"?([0-9a-fA-F]{40})"?`)
	revisionRe    = regexp.MustCompile(`(?i)\brev(?:ision)?\s*([0-9]+)\b`)
	SerialRe      = regexp.MustCompile(`\b(SLUS|SCUS|SLES|SCES|SLPS|SLPM|SCPS|NUS|CUSA)[-_ ]?(\d{3,5}(?:\.\d{2})?)\b`)
	versionCodeRe = regexp.MustCompile(`^[A-Z0-9]{3}[A-Z][0-9A-Z]{2}`)
)

func IsRetailMainDOL(path string) bool {
	return strings.EqualFold(filepath.Base(path), "main.dol")
}

// DTKInputSHA returns the hash of the user's required retail DOL. build.sha1
// describes the project's generated output and may intentionally differ (for
// example when DTK cleans exception tables), so it is only a legacy fallback.
func DTKInputSHA(configYML, buildSHA string) string {
	if m := yamlHashRe.FindStringSubmatch(configYML); m != nil {
		return strings.ToLower(m[1])
	}
	if m := shaRe.FindStringSubmatch(buildSHA); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

func DTKRevision(readme, version, sha string) string {
	for _, line := range strings.Split(readme, "\n") {
		if !strings.Contains(strings.ToUpper(line), strings.ToUpper(version)) ||
			(sha != "" && !strings.Contains(strings.ToLower(line), strings.ToLower(sha))) {
			continue
		}
		if m := revisionRe.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return ""
}

func Round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }

func PlatformName(p string) string {
	return map[string]string{"gc": "GameCube", "wii": "Wii", "n64": "N64", "ps": "PS1", "ps1": "PS1", "psx": "PS1",
		"ps2": "PS2", "psp": "PSP", "nds": "DS", "gba": "GBA", "gb": "Game Boy", "gbc": "Game Boy Color",
		"switch": "Switch", "3ds": "3DS", "snes": "SNES", "nes": "NES", "saturn": "Saturn", "dc": "Dreamcast",
		"xbox": "Xbox", "xbox360": "Xbox 360", "x360": "Xbox 360", "xenon": "Xbox 360", "pc": "PC", "win32": "PC", "wiiu": "Wii U"}[strings.ToLower(p)]
}

var consoleWords = []struct {
	re   *regexp.Regexp
	name string
}{
	{regexp.MustCompile(`(?i)\bgame ?cube\b|\bngc\b|\bGCN\b`), "GameCube"},
	{regexp.MustCompile(`(?i)\bwii ?u\b`), "Wii U"},
	{regexp.MustCompile(`(?i)\bwii\b`), "Wii"},
	{regexp.MustCompile(`(?i)\bn64\b|nintendo 64`), "N64"},
	{regexp.MustCompile(`(?i)\bps2\b|playstation[ -]?2\b`), "PS2"},
	{regexp.MustCompile(`(?i)\bpsx\b|\bps1\b|playstation[ -]?(1|one)\b|\bplaystation($|[^-\s0-9])|playstation\s+[^0-9\s]`), "PS1"},
	{regexp.MustCompile(`(?i)\bpsp\b`), "PSP"},
	{regexp.MustCompile(`(?i)\bnds\b|nintendo ds\b|\bDS\b`), "DS"},
	{regexp.MustCompile(`(?i)\bgba\b|game ?boy advance`), "GBA"},
	{regexp.MustCompile(`(?i)nintendo switch`), "Switch"},
	{regexp.MustCompile(`(?i)\bsnes\b|super nintendo`), "SNES"},
	{regexp.MustCompile(`(?i)\bdreamcast\b`), "Dreamcast"},
	{regexp.MustCompile(`(?i)\bsaturn\b`), "Saturn"},
	{regexp.MustCompile(`(?i)\bxbox[ -]?360\b|\bx360\b`), "Xbox 360"},
	{regexp.MustCompile(`(?i)\bxbox\b`), "Xbox"},
}

func GuessConsole(r Repo, readme, ver string) string {
	if versionCodeRe.MatchString(ver) {
		switch ver[0] {
		case 'G', 'D':
			return "GameCube"
		case 'R', 'S':
			return "Wii"
		}
	}
	if strings.HasPrefix(ver, "SLUS") || strings.HasPrefix(ver, "SLES") || strings.HasPrefix(ver, "SCUS") {
		// ambiguous between PS1/PS2: fall through to text
	}
	for _, t := range r.Topics {
		switch t {
		case "nintendo-switch", "switch":
			return "Switch"
		}
	}
	head := readme
	if len(head) > 3000 {
		head = head[:3000]
	}
	// the console named first wins (description and topics before the README)
	for _, text := range []string{r.Description + " " + strings.Join(r.Topics, " "), head} {
		best, at := "", len(text)+1
		for _, c := range consoleWords {
			if loc := c.re.FindStringIndex(text); loc != nil && loc[0] < at {
				best, at = c.name, loc[0]
			}
		}
		if best != "" {
			return best
		}
	}
	return ""
}

var (
	descGameRe = regexp.MustCompile(`(?i)(?:decompilation|decomp|disassembly|reverse[- ]engineering)\s+(?:project\s+)?(?:of|for)\s+(?:the\s+game\s+)?(?:[_*]+)?(.+?)(?:[_*]+)?\s*(?:\(|\bfor the\b|\bfor\b|\bon\b|\bin\b|[.,;]|$)`)
	descLeadRe = regexp.MustCompile(`^(.+?)\s+(?:matching\s+)?(?:decompilation|decomp)\b`)
	mdEmph     = regexp.MustCompile("[*`]")
	mdNoise    = regexp.MustCompile(`[*_` + "`" + `]`)
)

// knownNames: repositories whose own text does not name the game plainly. Checked by hand (disc ID or repository page).
var knownNames = map[string]string{
	"freeqaz/rb3":                     "Rock Band 3",
	"grien25/sdwiidecomp":             "Spider-Man: Shattered Dimensions",
	"nautaro/dbz-bt4-tag-team-decomp": "Dragon Ball Z: Budokai Tenkaichi 4",
}

func GameName(r Repo, readme string) string {
	if n := knownNames[strings.ToLower(r.FullName)]; n != "" {
		return n
	}
	for _, s := range []string{r.Description, FirstProse(readme)} {
		if m := descGameRe.FindStringSubmatch(s); m != nil {
			if n := tidyName(m[1]); len(n) > 2 && len(n) < 80 {
				return n
			}
		}
		if m := descLeadRe.FindStringSubmatch(s); m != nil {
			n := tidyName(m[1])
			if low := strings.ToLower(n); len(n) > 2 && len(n) < 60 && !strings.HasPrefix(low, "a ") && !strings.HasPrefix(low, "an ") && low != "matching" && !strings.HasPrefix(low, "work") {
				return n
			}
		}
	}
	name := r.FullName[strings.Index(r.FullName, "/")+1:]
	return strings.TrimSuffix(strings.TrimSuffix(name, "-decomp"), "_decomp")
}

var nameTail = regexp.MustCompile(`(?i)\s+(made|built|done|written)\s+(with|using|by)\b.*$|\s+using\s+.*$`)

func tidyName(n string) string {
	n = html.UnescapeString(mdNoise.ReplaceAllString(n, ""))
	if i := strings.Index(n, " - "); i > 2 {
		n = n[:i]
	}
	return strings.TrimSpace(nameTail.ReplaceAllString(n, ""))
}

func FirstProse(md string) string {
	for _, ln := range strings.Split(md, "\n") {
		t := strings.TrimSpace(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(ln, ""))
		if len(t) > 30 && !strings.HasPrefix(t, "[") && !strings.HasPrefix(t, "!") && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "|") {
			return t
		}
	}
	return ""
}

func RegionFromVersion(v string) string {
	if len(v) >= 4 && versionCodeRe.MatchString(v) {
		switch v[3] {
		case 'E':
			return "USA"
		case 'P':
			return "EUR"
		case 'J':
			return "JPN"
		case 'K':
			return "KOR"
		}
	}
	switch {
	case strings.HasPrefix(v, "SLUS"), strings.HasPrefix(v, "SCUS"), strings.Contains(strings.ToLower(v), "us"):
		return "USA"
	case strings.HasPrefix(v, "SLES"), strings.HasPrefix(v, "SCES"):
		return "EUR"
	case strings.HasPrefix(v, "SLPS"), strings.HasPrefix(v, "SLPM"), strings.HasPrefix(v, "SCPS"):
		return "JPN"
	}
	return ""
}

// ---------- look ----------

var styles = []struct {
	re    *regexp.Regexp
	emoji string
	color string
}{
	{regexp.MustCompile(`(?i)four swords`), "🗡️", "#3fa34d"},
	{regexp.MustCompile(`(?i)wind waker`), "⛵", "#2f8fd8"},
	{regexp.MustCompile(`(?i)twilight princess`), "🐺", "#6b5b95"},
	{regexp.MustCompile(`(?i)skyward`), "🪽", "#4fb3bf"},
	{regexp.MustCompile(`(?i)majora`), "🌙", "#8e44ad"},
	{regexp.MustCompile(`(?i)ocarina`), "🎵", "#2e86c1"},
	{regexp.MustCompile(`(?i)zelda`), "🗡️", "#3fa34d"},
	{regexp.MustCompile(`(?i)melee|smash`), "🥊", "#c0392b"},
	{regexp.MustCompile(`(?i)pikmin`), "🌱", "#e74c3c"},
	{regexp.MustCompile(`(?i)galaxy`), "🌌", "#283593"},
	{regexp.MustCompile(`(?i)sunshine`), "☀️", "#f39c12"},
	{regexp.MustCompile(`(?i)paper mario`), "📜", "#d35400"},
	{regexp.MustCompile(`(?i)kart`), "🏎️", "#e53935"},
	{regexp.MustCompile(`(?i)mario`), "🍄", "#e53935"},
	{regexp.MustCompile(`(?i)metroid`), "🚀", "#ff7043"},
	{regexp.MustCompile(`(?i)kirby`), "🌸", "#f48fb1"},
	{regexp.MustCompile(`(?i)pok[eé]mon`), "⚡", "#fbc02d"},
	{regexp.MustCompile(`(?i)animal crossing`), "🍃", "#66bb6a"},
	{regexp.MustCompile(`(?i)star ?fox`), "🦊", "#ff8f00"},
	{regexp.MustCompile(`(?i)sonic`), "💨", "#1e88e5"},
	{regexp.MustCompile(`(?i)guitar hero|rock ?band`), "🎸", "#d81b60"},
	{regexp.MustCompile(`(?i)donkey kong`), "🍌", "#8d6e63"},
	{regexp.MustCompile(`(?i)luigi`), "👻", "#43a047"},
	{regexp.MustCompile(`(?i)yoshi`), "🦖", "#7cb342"},
	{regexp.MustCompile(`(?i)wario`), "💰", "#fdd835"},
	{regexp.MustCompile(`(?i)fire emblem`), "⚔️", "#3949ab"},
	{regexp.MustCompile(`(?i)crash|spyro`), "🦊", "#ef6c00"},
	{regexp.MustCompile(`(?i)racing|rally|speed`), "🏁", "#546e7a"},
	{regexp.MustCompile(`(?i)soccer|football|tennis|golf|baseball|sports`), "⚽", "#2e7d32"},
}

func StyleFor(game, console string) (string, string) {
	for _, s := range styles {
		if s.re.MatchString(game) {
			return s.emoji, s.color
		}
	}
	palette := []string{"#5c6bc0", "#26a69a", "#ab47bc", "#ef5350", "#ffa726", "#42a5f5", "#8d6e63", "#78909c"}
	h := fnv.New32a()
	h.Write([]byte(game))
	return "🎮", palette[h.Sum32()%uint32(len(palette))]
}

var idBad = regexp.MustCompile(`[^a-z0-9-]+`)

func MakeID(repo string, used map[string]bool) string {
	owner, name, _ := strings.Cut(strings.ToLower(repo), "/")
	base := strings.Trim(idBad.ReplaceAllString(name, "-"), "-")
	for _, suf := range []string{"-decomp", "-decompilation"} {
		base = strings.TrimSuffix(base, suf)
	}
	id := base
	if used[id] || id == "" {
		id = strings.Trim(idBad.ReplaceAllString(owner, "-"), "-") + "-" + base
	}
	used[id] = true
	return id
}

// DTK is what a project built on the public decomp-toolkit template says about its game.
type DTK struct{ Version, Revision, SHA1, DolPath, OrigDir, Report string }

// ReadDTK reads the template's settings as text. dirs are the folders in config/, prefer is a version chosen by
// the team or by us, other a version named by a public progress list. read returns "" for a missing file.
func ReadDTK(conf, readme string, dirs []string, prefer, other string, read func(string) string) (DTK, bool) {
	if !strings.Contains(conf, "objdiff") || len(dirs) == 0 {
		return DTK{}, false
	}
	var versions []string
	if m := versionsRe.FindStringSubmatch(conf); m != nil {
		for _, q := range quotedRe.FindAllStringSubmatch(m[1], -1) {
			versions = append(versions, q[1])
		}
	}
	isDir := func(v string) bool {
		for _, d := range dirs {
			if d == v {
				return true
			}
		}
		return false
	}
	ver := ""
	if isDir(prefer) {
		ver = prefer
	} else if m := defIndexRe.FindStringSubmatch(conf); m != nil && isDir(m[1]) {
		ver = m[1]
	} else if m := defNumRe.FindStringSubmatch(conf); m != nil {
		if i, _ := strconv.Atoi(m[1]); i < len(versions) && isDir(versions[i]) {
			ver = versions[i]
		}
	}
	if ver == "" && isDir(other) {
		ver = other
	}
	if ver == "" { // prefer a USA disc code (4th letter E), then the first listed version
		cands := versions
		if len(cands) == 0 {
			cands = dirs
		}
		for _, v := range cands {
			if isDir(v) && len(v) >= 4 && v[3] == 'E' {
				ver = v
				break
			}
		}
		if ver == "" {
			for _, v := range cands {
				if isDir(v) {
					ver = v
					break
				}
			}
		}
	}
	if ver == "" {
		return DTK{}, false
	}
	yml := read("config/" + ver + "/config.yml")
	sha := DTKInputSHA(yml, read("config/"+ver+"/build.sha1"))
	revision := DTKRevision(readme, ver, sha)
	obj, base := "", ""
	if m := yamlObjRe.FindStringSubmatch(yml); m != nil {
		obj = m[1]
	}
	if m := yamlBaseRe.FindStringSubmatch(yml); m != nil {
		base = strings.TrimRight(m[1], "/")
	}
	if sha == "" || !IsRetailMainDOL(obj) {
		return DTK{}, false // not the exact retail GameCube/Wii main.dol the app can extract from a disc
	}
	dol := obj
	if base != "" && !strings.HasPrefix(obj, base+"/") {
		dol = base + "/" + obj
	}
	orig := base
	if orig == "" {
		orig = strings.TrimSuffix(strings.TrimSuffix(dol, "main.dol"), "/")
		orig = strings.TrimSuffix(strings.TrimSuffix(orig, "sys"), "/")
	}
	report := "build/" + ver + "/report.json"
	if strings.Contains(conf, "report_honest.json") {
		report = "build/" + ver + "/report_honest.json"
	}
	return DTK{ver, revision, sha, dol, orig, report}, true
}
