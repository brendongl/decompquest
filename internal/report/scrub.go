package report

import (
	"net"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// The scrubber prefers removing too much over leaking something. It runs in the app before the preview, again
// when the user presses Send, and once more in the service.

const gameExt = `iso|rvz|wbfs|wia|ciso|gcm|gcz|nfs|nkit|dol|elf|rel|z64|n64|v64|bin|cue|chd|zip|rar|7z|tar|tgz|gz`

var (
	ansiRe    = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	pemRe     = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*KEY-----.*?(-----END [A-Z ]*KEY-----|$)`)
	secretRe  = regexp.MustCompile(`(?i)\b([a-z0-9_-]*(?:api[_-]?key|token|secret|passw(?:or)?d|cookie|credential)[a-z0-9_-]*)(["']?\s*[=:]\s*["']?)[^\s"']+`)
	authRe    = regexp.MustCompile(`(?i)\b(authorization["']?\s*[=:]\s*["']?)[^\n"']+`)
	bearerRe  = regexp.MustCompile(`(?i)\b(bearer|basic) +[a-z0-9._~+/=-]{8,}`)
	urlRe     = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]{1,12}://[^\s"'<>\x60]+`)
	githubRe  = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(?:/(?:issues|pull)/[0-9]+)?$`)
	emailRe   = regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9-]+(?:\.[a-z0-9-]+)+`)
	winPathRe = regexp.MustCompile(`(?:\b[A-Za-z]:[\\/]|\\\\[A-Za-z0-9._-]+\\|%[A-Za-z]+%[\\/])[^\n"'<>|*?:]*`)
	// Personal places may contain spaces, so everything up to a quote, a colon or the end of the line goes.
	homePathRe = regexp.MustCompile(`(?:/(?:home|Users|root|mnt|media|Volumes|run/media|run/user|srv|data)/|~/)[^\n"'<>|*?:]*`)
	absPathRe  = regexp.MustCompile(`(^|[\s"'=(\[,:])(/[^\s"'<>|*?:/]+(?:/[^\s"'<>|*?:]*)+)`)
	codeFileRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,60}\.(?:py|c|cc|cpp|h|hpp|go|js)$`)
	gameFileRe = regexp.MustCompile(`(?i)[^\s"'/\\:<>|]+(?: [^\s"'/\\:<>|]+){0,8}\.(?:` + gameExt + `)\b|\S+\.(?:` + gameExt + `)\b`)
	ipv4Re     = regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b(?::[0-9]{1,5}\b)?`)
	ipv6Re     = regexp.MustCompile(`(?i)\[?[0-9a-f]*:[0-9a-f:.]*:[0-9a-f.]*(?:%[a-z0-9]+)?\]?`)
	macRe      = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}\b`)
	hostRe     = regexp.MustCompile(`(?i)\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:local|lan|internal|home|ts\.net|trycloudflare\.com)\b`)
	linkCodeRe = regexp.MustCompile(`(?i)\bowl-[a-z0-9]{6,}\b`)
	keyRe      = regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_-]{8,}|\bgh[a-z]_[A-Za-z0-9]{8,}|\bgithub_pat_[A-Za-z0-9_]{8,}|\bxox[a-z]-[A-Za-z0-9-]{8,}|\bAKIA[A-Z0-9]{12,}|\bAIza[A-Za-z0-9_-]{16,}|\beyJ[A-Za-z0-9_.-]{16,}`)
	longRe     = regexp.MustCompile(`[A-Za-z0-9_+=-]{20,}`)
	spaceRe    = regexp.MustCompile(`[ \t]+\n`)
	blankRe    = regexp.MustCompile(`\n{3,}`)
)

// Words too common to be somebody's private name.
var commonWords = map[string]bool{"admin": true, "user": true, "root": true, "home": true, "data": true, "work": true,
	"spare": true, "app": true, "game": true, "games": true, "localhost": true, "ubuntu": true, "desktop": true, "windows": true,
	"linux": true, "docker": true, "decompquest": true, "sparecycles": true}

// Scrub removes anything that could identify a person, a computer or a game file. private lists exact strings the
// caller knows are private (user name, folders, link codes); matching ignores case.
func Scrub(s string, private ...string) string {
	s = ansiRe.ReplaceAllString(strings.ToValidUTF8(s, ""), "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		// Control, zero-width and direction-changing characters can hide text from a person reading the preview.
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Co, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, s)
	s = pemRe.ReplaceAllString(s, "[removed]")
	s = replacePrivate(s, private)
	s = urlRe.ReplaceAllStringFunc(s, func(u string) string {
		if trimmed := strings.TrimRight(u, ".,;)"); githubRe.MatchString(trimmed) {
			return trimmed
		}
		return "[link]"
	})
	s = authRe.ReplaceAllString(s, "${1}[removed]")
	s = bearerRe.ReplaceAllString(s, "[removed]")
	s = secretRe.ReplaceAllString(s, "${1}${2}[removed]")
	s = keyRe.ReplaceAllString(s, "[removed]")
	s = emailRe.ReplaceAllString(s, "[email]")
	s = winPathRe.ReplaceAllStringFunc(s, hidePath)
	// github.com links were checked above; a slash inside them is not a folder on this computer.
	s = outsideLinks(s, func(s string) string {
		s = homePathRe.ReplaceAllStringFunc(s, hidePath)
		s = absPathRe.ReplaceAllStringFunc(s, func(m string) string {
			i := strings.IndexByte(m, '/')
			return m[:i] + hidePath(m[i:])
		})
		s = gameFileRe.ReplaceAllString(s, "[game file]")
		s = macRe.ReplaceAllString(s, "[address]")
		s = ipv4Re.ReplaceAllString(s, "[address]")
		s = ipv6Re.ReplaceAllStringFunc(s, hideIPv6)
		s = hostRe.ReplaceAllString(s, "[address]")
		s = linkCodeRe.ReplaceAllString(s, "[removed]")
		return longRe.ReplaceAllStringFunc(s, hideRandom)
	})
	s = spaceRe.ReplaceAllString(s, "\n")
	return strings.TrimSpace(blankRe.ReplaceAllString(s, "\n\n"))
}

var linkRe = regexp.MustCompile(`https://github\.com/[A-Za-z0-9_./-]+`)

func outsideLinks(s string, f func(string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range linkRe.FindAllStringIndex(s, -1) {
		b.WriteString(f(s[last:m[0]]))
		b.WriteString(s[m[0]:m[1]])
		last = m[1]
	}
	b.WriteString(f(s[last:]))
	return b.String()
}

func replacePrivate(s string, private []string) string {
	values := append([]string(nil), private...)
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) }) // the longest first
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) < 3 || commonWords[strings.ToLower(v)] {
			continue
		}
		pattern := regexp.QuoteMeta(v)
		if isWordByte(v[0]) {
			pattern = `\b` + pattern
		}
		if isWordByte(v[len(v)-1]) {
			pattern += `\b`
		}
		if re, err := regexp.Compile(`(?i)` + pattern); err == nil {
			s = re.ReplaceAllLiteralString(s, "[private]")
		}
	}
	return s
}

func isWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// hidePath keeps only the name of a source file, which helps find the bug and says nothing about the person.
func hidePath(p string) string {
	trailing := ""
	if t := strings.TrimRight(p, " ,.;)]"); t != p {
		p, trailing = t, p[len(t):]
	}
	name := p[strings.LastIndexAny(p, `/\`)+1:]
	if codeFileRe.MatchString(name) {
		return "[path]/" + name + trailing
	}
	return "[path]" + trailing
}

func hideIPv6(m string) string {
	host := strings.Trim(m, "[]")
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	if strings.Trim(host, ":") != "" && net.ParseIP(host) != nil {
		return "[address]"
	}
	return m
}

// hideRandom removes long letter-and-digit runs (keys, ids, hashes). Compiler names such as
// play__10JASChannelFv carry a double underscore and stay readable.
func hideRandom(m string) string {
	digits, letters := 0, 0
	for i := 0; i < len(m); i++ {
		switch b := m[i]; {
		case b >= '0' && b <= '9':
			digits++
		case b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z':
			letters++
		}
	}
	if digits < 2 || letters < 2 || (strings.Contains(m, "__") && !strings.ContainsAny(m, "-+=")) {
		return m
	}
	return "[removed]"
}
