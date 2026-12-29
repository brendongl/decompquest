package report

import (
	"regexp"
	"strings"
)

// Known is what the caller knows about the text it wants cleaned.
type Known struct {
	Private []string // exact strings that must go: user name, folders, link codes
	Repos   []string // owner/name of the catalogue's repositories, the only ones a report may name
}

// GitHub names show up in hand-in errors, also names this app never stored or has already forgotten. They are found
// by the place they stand in, and then removed everywhere else in the report too.
const login = `[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})`

var (
	repoPathRe = regexp.MustCompile(`(?i)\b(repos/|users/|githubusercontent\.com/|github\.com[/:])(` + login + `)(?:/([A-Za-z0-9._-]+))?`)
	pairRe     = regexp.MustCompile(`\b(` + login + `)/([A-Za-z0-9._-]+)`)
	signedInRe = regexp.MustCompile(`(?i)\b((?:signed|logged) in(?: to \S+)? (?:as|account) @?)(` + login + `)`)
	agreedRe   = regexp.MustCompile(`(?i)\b(but )(` + login + `)( agreed)`)
	jsonNameRe = regexp.MustCompile(`(?i)("(?:login|full_name|owner|user)"\s*:\s*")(` + login + `)(/[^"]*)?`)
	headRe     = regexp.MustCompile(`\b()(` + login + `)(:(?:decompquest|sparecycles)/)`)
	branchRe   = regexp.MustCompile(`(^|[^A-Za-z0-9/\]]|heads/)(decompquest|sparecycles)/[A-Za-z0-9._-]+`) // our branches carry the login
	mentionRe  = regexp.MustCompile(`(^|[\s(*])@(` + login + `)`)
	// First parts of github.com addresses and words after "signed in as" that are not accounts.
	notAccounts = map[string]bool{"login": true, "settings": true, "apps": true, "orgs": true, "features": true,
		"search": true, "topics": true, "you": true, "the": true, "another": true, "someone": true, "somebody": true}
)

// hideAccounts replaces GitHub names and also returns them.
func hideAccounts(s string, repos []string) (string, []string) {
	listed, repoNames, owners := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, r := range repos {
		r = strings.ToLower(r)
		owner, name, _ := strings.Cut(r, "/")
		listed[r], repoNames[name], owners[owner] = true, true, true
	}
	isListed := func(owner, name string) bool {
		return listed[strings.ToLower(owner+"/"+strings.TrimSuffix(strings.TrimRight(name, "."), ".git"))]
	}
	var found []string
	note := func(name string) {
		if l := strings.ToLower(name); len(l) >= 4 && !owners[l] && !commonWords[l] {
			found = append(found, name)
		}
	}
	s = repoPathRe.ReplaceAllStringFunc(s, func(m string) string {
		p := repoPathRe.FindStringSubmatch(m)
		if notAccounts[strings.ToLower(p[2])] || isListed(p[2], p[3]) {
			return m
		}
		note(p[2])
		return p[1] + "[account]" + m[len(p[1])+len(p[2]):]
	})
	for _, re := range []*regexp.Regexp{signedInRe, agreedRe, jsonNameRe, headRe} {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			p := re.FindStringSubmatch(m)
			if notAccounts[strings.ToLower(p[2])] {
				return m
			}
			note(p[2])
			return p[1] + "[account]" + m[len(p[1])+len(p[2]):]
		})
	}
	s = branchRe.ReplaceAllString(s, "${1}${2}/[branch]")
	s = mentionRe.ReplaceAllString(s, "${1}[account]")
	// A fork keeps the name of the project's repository.
	s = pairRe.ReplaceAllStringFunc(s, func(m string) string {
		p := pairRe.FindStringSubmatch(m)
		name := strings.ToLower(strings.TrimSuffix(strings.TrimRight(p[2], "."), ".git"))
		if !repoNames[name] || isListed(p[1], p[2]) || strings.EqualFold(p[1], "repos") {
			return m
		}
		return "[account]/" + p[2]
	})
	return s, found
}
