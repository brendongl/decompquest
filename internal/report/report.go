// Package report is the shape of a problem report. The app and the public service share it, so both apply the
// same limits and the same scrubber, and the preview in the app is exactly what the service receives.
package report

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	MaxWhat  = 2000
	MaxError = 600
	MaxLog   = 2000
	MaxBody  = 16 << 10 // the whole JSON request
)

// Report holds every field that can ever leave the user's computer. There is no free-form "extra" field.
type Report struct {
	What    string `json:"what,omitempty"`    // the user's own words
	Version string `json:"version,omitempty"` // app version
	System  string `json:"system,omitempty"`  // one of a fixed set, see System
	Project string `json:"project,omitempty"` // project id from the public catalogue
	Error   string `json:"error,omitempty"`   // last error message
	Log     string `json:"log,omitempty"`     // a few recognised log lines
}

var (
	// Only the shapes our releases and test builds have: free text here would be a way past the text boxes.
	versionRe = regexp.MustCompile(`^v?[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,4}(-(alpha|beta|rc|preview)(\.[0-9]{1,4}|-dev)?|-(dev|test|store))?$`)
	projectRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	systems   = map[string]string{"windows": "Windows", "linux": "Linux", "darwin": "macOS"}
	arches    = map[string]string{"amd64": "64-bit", "arm64": "ARM 64-bit", "386": "32-bit"}
)

// System turns Go's platform names into the only system descriptions a report may contain.
func System(goos, goarch string, docker bool) string {
	name, arch := systems[goos], arches[goarch]
	if name == "" || arch == "" {
		return ""
	}
	if docker {
		return name + ", " + arch + ", Docker"
	}
	return name + ", " + arch
}

func validSystem(s string) bool {
	for goos := range systems {
		for goarch := range arches {
			if s == System(goos, goarch, false) || s == System(goos, goarch, true) {
				return true
			}
		}
	}
	return false
}

// Clean applies the allow-list first (a structured field that does not look right is dropped, never passed on)
// and the scrubber second. It is idempotent: cleaning a cleaned report changes nothing.
func (r Report) Clean(known Known) Report {
	_, names := hideAccounts(r.What+"\n"+r.Error+"\n"+r.Log, known.Repos)
	known.Private = append(append([]string(nil), known.Private...), names...)
	out := Report{
		What:  field(r.What, MaxWhat, known),
		Error: field(r.Error, MaxError, known),
		Log:   field(r.Log, MaxLog, known),
	}
	if v := strings.TrimSpace(r.Version); versionRe.MatchString(v) {
		out.Version = v
	}
	if v := strings.TrimSpace(r.System); validSystem(v) {
		out.System = v
	}
	if v := strings.TrimSpace(r.Project); projectRe.MatchString(v) {
		out.Project = v
	}
	return out
}

// Empty: nothing a person could act on.
func (r Report) Empty() bool {
	return len(strings.TrimSpace(r.What)) < 5 && strings.TrimSpace(r.Error) == ""
}

// Text is the readable form used by "Copy the report".
func (r Report) Text() string {
	var b strings.Builder
	add := func(label, value string) {
		if value == "" {
			return
		}
		if strings.Contains(value, "\n") {
			b.WriteString(label + ":\n" + value + "\n\n")
		} else {
			b.WriteString(label + ": " + value + "\n")
		}
	}
	add("What happened", r.What)
	add("App version", r.Version)
	add("System", r.System)
	add("Project", r.Project)
	add("Error message", r.Error)
	add("Recent app log", r.Log)
	return strings.TrimSpace(b.String()) + "\n"
}

// field scrubs until nothing changes, because a replacement or a cut can bring two harmless halves together.
func field(s string, max int, known Known) string {
	for i := 0; i < 8; i++ {
		next, _ := hideAccounts(s, known.Repos)
		next = limit(Scrub(next, known.Private...), max)
		if next == s {
			break
		}
		s = next
	}
	return s
}

func limit(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.TrimSpace(s[:n])
}
