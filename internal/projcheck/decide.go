package projcheck

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/sparecycles/sparecycles/internal/teamfile"
)

// The states of a submitted project. The words shown to people are in Verdict.Reason.
const (
	Waiting   = "waiting"  // the team's file is not there yet
	Listed    = "listed"   // people can work on it
	Checking  = "checking" // on the "Coming later" page; nothing from it runs on anybody's computer
	NeedsLook = "look"     // something contradicts itself; not shown until it is fixed or a person decided
	Refused   = "refused"
	Gone      = "gone"
)

// How an approval came about.
const (
	ByTemplate = "template" // everything that runs is the public template, unchanged
	ByReview   = "review"   // a person read the scripts, see reviewed.json
	// ByStart: the scripts of the day pinning began, taken as they were. Nobody has read them. It only means that
	// they cannot change unnoticed from here on.
	ByStart = "starting point, not read by a person"
)

// Approval is what a project's build scripts were when they were let through.
type Approval struct {
	Commit  string `json:"commit"`
	Scripts string `json:"scripts"` // Verdict.Scripts at that commit
	How     string `json:"how"`     // ByTemplate, ByReview or ByStart
}

type Verdict struct {
	State    string    `json:"state"`
	Reason   string    `json:"reason,omitempty"`
	Details  []string  `json:"details,omitempty"`
	Agreed   bool      `json:"agreed"`             // the team's file is valid and says yes
	Approval *Approval `json:"approval,omitempty"` // the exact commit people build; nil = nobody builds it
	Held     bool      `json:"held,omitempty"`     // newer code exists whose build scripts are not approved
	Scripts  string    `json:"scripts,omitempty"`  // what a reviewer approves
}

// Known is what we already decided about a project.
type Known struct {
	RepoID   int64
	Approval *Approval
	Reviewed string // Verdict.Scripts a person approved
	Config   string // a remark about the settings files that was there from the start (see ByStart)
}

// ScriptCheck is the answer of buildcheck.py.
type ScriptCheck struct {
	OK       bool     `json:"ok"`
	Problems []string `json:"problems"`
	Skeleton string   `json:"skeleton"`
}

// CheckConfigure runs our own checker on the text of configure.py. The project's file is never run.
func CheckConfigure(ctx context.Context, python string, source []byte) (ScriptCheck, error) {
	var out ScriptCheck
	dir, err := os.MkdirTemp("", "buildcheck-")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(dir)
	if err := errors.Join(os.WriteFile(filepath.Join(dir, "buildcheck.py"), BuildCheck, 0o600), os.WriteFile(filepath.Join(dir, "known.json"), knownJSON, 0o600)); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", filepath.Join(dir, "buildcheck.py"))
	cmd.Dir, cmd.Env, cmd.Stdin = dir, []string{"PATH=" + os.Getenv("PATH"), "SYSTEMROOT=" + os.Getenv("SYSTEMROOT")}, bytes.NewReader(source)
	b, err := cmd.Output()
	if err != nil || json.Unmarshal(b, &out) != nil || out.Skeleton == "" {
		// A file that breaks the checker is a file that did not pass it.
		sum := sha256.Sum256(source)
		return ScriptCheck{Problems: []string{"configure.py could not be checked"}, Skeleton: hex.EncodeToString(sum[:])}, ctx.Err()
	}
	return out, nil
}

// ScriptsHash joins the file list's hash with the program part of configure.py.
func ScriptsHash(look Look, check ScriptCheck) string {
	sum := sha256.Sum256([]byte(look.Scripts + "\n" + check.Skeleton))
	return hex.EncodeToString(sum[:])
}

// Some shortens a list for people.
func Some(list []string) []string {
	if len(list) > 5 {
		return append(append([]string{}, list[:5]...), "and more")
	}
	return list
}

// Approve says on what grounds the build scripts of f may run on people's computers. how is empty when there are
// none, and why then lists what a person should look at.
func Approve(f *Facts, check ScriptCheck, config string, old Known) (how string, why []string, scripts string) {
	scripts = ScriptsHash(f.Look, check)
	for _, p := range f.Look.Changed {
		why = append(why, p+" differs from the public template.")
	}
	why = append(why, f.Look.Strange...)
	if _, own := f.Files.find("tools/gate.py"); own {
		why = append(why, "tools/gate.py is a check of your own, which DecompQuest does not run yet.")
	}
	for _, p := range check.Problems {
		why = append(why, "configure.py, "+p+".")
	}
	if config != "" {
		why = append(why, config)
	}
	switch {
	case len(why) == 0 && check.OK:
		how = ByTemplate
	case config != "" && (config != old.Config || old.Approval == nil): // no review of the scripts covers this
	case old.Reviewed != "" && old.Reviewed == scripts:
		how = ByReview
	case old.Approval != nil && old.Approval.Scripts == scripts:
		how = old.Approval.How
	}
	return how, why, scripts
}

// Decide applies the rules in a fixed order. It reads nothing and asks nobody, so the same input always gives the
// same answer. config is GitHub.ConfigProblem's answer.
func Decide(f *Facts, check ScriptCheck, config string, old Known) Verdict {
	how, why, scripts := Approve(f, check, config, old)
	v := Verdict{Scripts: scripts}
	stop := func(state, reason string, details ...string) Verdict {
		v.State, v.Reason, v.Details = state, reason, Some(details)
		return v
	}
	switch {
	case old.RepoID != 0 && old.RepoID != f.RepoID:
		return stop(NeedsLook, "Another repository now uses this name, so the earlier agreement no longer counts.")
	case f.Archived:
		return stop(Refused, "The repository is archived, so it cannot take pull requests.")
	case f.TeamProblem != "":
		return stop(Waiting, "We found "+teamfile.Name+", but "+f.TeamProblem+".")
	case f.Team == nil:
		return stop(Waiting, "Waiting for "+teamfile.Name+" on the "+f.Branch+" branch.")
	case !f.Team.AcceptsAI:
		return stop(Refused, "The project's own file says it does not take AI-assisted work.")
	case len(f.Look.GameFiles) > 0:
		return stop(Refused, "The repository seems to hold files from the original game. We cannot list it with those.", f.Look.GameFiles...)
	case f.AIPolicy == "banned":
		return stop(NeedsLook, "The project's own documents say no to AI work, but "+teamfile.Name+" says yes. Please make them agree.", f.AIEvidence)
	case f.Fork:
		return stop(NeedsLook, "This is a fork. A person has to check that it is a project of its own.")
	}
	v.Agreed = true
	switch {
	case f.Finished:
		return stop(Checking, "Already fully rebuilt.")
	case f.Console != "GameCube" && f.Console != "Wii":
		if f.Console == "" {
			return stop(Checking, "We could not tell which console this is for.")
		}
		return stop(Checking, "DecompQuest cannot build "+f.Console+" games yet.")
	case f.Template != "dtk" || !isSHA(f.SHA1):
		return stop(Checking, "It is not built with the usual GameCube and Wii tools, or the original file's checksum is missing.")
	case f.Team.Claim == "issue":
		return stop(Checking, "The team wants each file claimed in an issue first. DecompQuest cannot do that yet.")
	case f.Team.ExtraCheck != "":
		return stop(Checking, "The team asks for an extra check. DecompQuest never runs a command it was sent, so a person has to add it first.")
	}
	if how != "" {
		v.Approval = &Approval{Commit: f.Commit, Scripts: v.Scripts, How: how}
		return stop(Listed, "")
	}
	if old.Approval != nil {
		v.Approval, v.Held = old.Approval, true
		return stop(Listed, "The build scripts changed. People keep working from the last checked version until a person has looked at the new ones.", why...)
	}
	return stop(Checking, "Being checked. This project has build scripts of its own, and we look at those before anybody's computer runs them.", why...)
}

// Outlook is what Decide would probably say once the team's file is there. The public service uses it: it does not
// read configure.py as closely as the listing job does, so it only ever promises a check.
func Outlook(f *Facts) Verdict {
	g := *f
	if g.Team == nil && g.TeamProblem == "" {
		g.Team = &teamfile.File{AcceptsAI: true, Claim: "none"}
	}
	return Decide(&g, ScriptCheck{OK: true}, "", Known{})
}
