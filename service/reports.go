package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/sparecycles/sparecycles/internal/report"
)

const (
	perAddressHour = 5
	perAddressDay  = 10
	everyoneHour   = 120
	maxWaiting     = 1000
	keepUnfiled    = 90 * 24 * time.Hour
)

// States of a problem. A problem is one GitHub issue; many reports can point at the same one.
const (
	stateWaiting = "waiting" // in our queue
	stateFiling  = "filing"  // being written to GitHub; after a crash we look for it before trying again
	stateOpen    = "open"
	stateWorking = "working"
	statePerson  = "person"
	stateFixed   = "fixed"
	stateClosed  = "closed"
)

type problem struct {
	ID          string        `json:"id"`
	Fingerprint string        `json:"fingerprint"`
	Report      report.Report `json:"report"` // the first report's text; removed once it is on GitHub
	Version     string        `json:"version"`
	Count       int           `json:"count"`
	Told        int           `json:"told"` // the last count mentioned on the issue
	State       string        `json:"state"`
	Issue       int           `json:"issue,omitempty"`
	FixedIn     string        `json:"fixedIn,omitempty"`
	Created     time.Time     `json:"created"`
	Checked     time.Time     `json:"checked"`
}

// ticket is what a reporter's link points at.
type ticket struct {
	Problem  string    `json:"problem"`
	Received time.Time `json:"received"`
}

const idAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

var idRe = regexp.MustCompile(`^[a-z0-9]{16}$`)

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err) // never hand out guessable links
	}
	for i := range b {
		b[i] = idAlphabet[int(b[i])%len(idAlphabet)]
	}
	return string(b)
}

var (
	digitsRe = regexp.MustCompile(`[0-9]+`)
	spacesRe = regexp.MustCompile(`\s+`)
)

// fingerprint is the same for the same error whatever its numbers, spacing and capitals.
func fingerprint(r report.Report) string {
	kind, text := "error", r.Error
	if text == "" {
		kind, text = "words", r.What
	}
	text = spacesRe.ReplaceAllString(digitsRe.ReplaceAllString(strings.ToLower(text), "#"), " ")
	sum := sha256.Sum256([]byte(kind + "|" + strings.TrimSpace(text)))
	return hex.EncodeToString(sum[:])
}

func (s *service) handleReport(w http.ResponseWriter, r *http.Request) {
	var in report.Report
	if !readJSON(w, r, report.MaxBody, &in) {
		return
	}
	if len(in.What) > report.MaxWhat || len(in.Error) > report.MaxError || len(in.Log) > report.MaxLog {
		fail(w, http.StatusRequestEntityTooLarge, "This report is too long. Shorten it and send it again.")
		return
	}
	in = in.Clean(report.Known{Repos: s.repos}) // the second scrub: never trust that the first one happened
	if !s.projects[in.Project] {
		in.Project = ""
	}
	if in.Empty() {
		fail(w, http.StatusBadRequest, "The report is empty. Say in a few words what happened.")
		return
	}
	who := s.visitor(r)
	raw, _ := json.Marshal(in)
	sum := sha256.Sum256(raw)
	key := who + string(sum[:])
	s.reportMu.Lock()
	defer s.reportMu.Unlock()
	if id := s.sameSender(key); id != "" { // a retry after a lost answer
		reply(w, http.StatusCreated, map[string]string{"id": id, "path": "/r/" + id})
		return
	}
	if !s.limits.Allow("hour|"+who, perAddressHour, time.Hour) || !s.limits.Allow("day|"+who, perAddressDay, 24*time.Hour) {
		fail(w, http.StatusTooManyRequests, "You have sent several reports already. Try again later today.")
		return
	}
	if !s.limits.Allow("everyone", everyoneHour, time.Hour) {
		fail(w, http.StatusServiceUnavailable, "Many reports are coming in right now. Try again in an hour.")
		return
	}

	now := s.now().UTC()
	fp := fingerprint(in)
	p, found := s.sameProblem(fp, in.Version)
	if found {
		p.Count++
	} else {
		waiting := 0
		s.problems.each(func(_ string, q problem) {
			if q.State == stateWaiting {
				waiting++
			}
		})
		if waiting >= maxWaiting {
			fail(w, http.StatusServiceUnavailable, "The inbox is full right now. Try again tomorrow, or copy the report and post it on GitHub.")
			return
		}
		p = problem{ID: newID(), Fingerprint: fp, Report: in, Version: in.Version, Count: 1, Told: 1, State: stateWaiting, Created: now}
	}
	id := newID()
	err := s.problems.set(p.ID, p)
	if err == nil {
		err = s.tickets.set(id, ticket{Problem: p.ID, Received: now})
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "The report could not be saved. Try again later.")
		return
	}
	s.taken[key] = id
	if !found {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	reply(w, http.StatusCreated, map[string]string{"id": id, "path": "/r/" + id})
}

// sameSender returns the link already given for exactly this report from this address today. Like the address hash it
// is kept in memory only and forgotten every day. The caller holds reportMu.
func (s *service) sameSender(key string) string {
	if day := s.now().UTC().Format("2006-01-02"); s.takenDay != day {
		s.taken, s.takenDay = map[string]string{}, day
	}
	return s.taken[key]
}

// sameProblem finds the problem a new report belongs to. It counts as a new problem when the old one was fixed in a
// version the reporter already has, or is old and was closed without a change or without a known version.
func (s *service) sameProblem(fp, version string) (problem, bool) {
	var best problem
	s.problems.each(func(_ string, p problem) {
		if p.Fingerprint == fp && p.Created.After(best.Created) {
			best = p
		}
	})
	settled := best.State == stateClosed || (best.State == stateFixed && best.FixedIn == "")
	if best.ID == "" || (settled && s.now().Sub(best.Created) > 14*24*time.Hour) {
		return problem{}, false
	}
	if best.State == stateFixed && best.FixedIn != "" && version != "" && !olderVersion(version, best.FixedIn) {
		return problem{}, false
	}
	return best, true
}

// olderVersion compares the numbers in two versions from left to right: 0.1.0-preview.7 is older than 0.1.0-preview.12.
func olderVersion(a, b string) bool {
	an, bn := digitsRe.FindAllString(a, -1), digitsRe.FindAllString(b, -1)
	for i := 0; i < 3 && i < len(an) && i < len(bn); i++ {
		if c := compareDigits(an[i], bn[i]); c != 0 {
			return c < 0
		}
	}
	apre, bpre := strings.Contains(a, "-"), strings.Contains(b, "-")
	if apre != bpre {
		return apre // 0.2.0-preview.1 comes before 0.2.0
	}
	for i := 3; i < len(an) && i < len(bn); i++ {
		if c := compareDigits(an[i], bn[i]); c != 0 {
			return c < 0
		}
	}
	return len(an) < len(bn)
}

func compareDigits(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

type status struct {
	State    string    `json:"state"`
	Title    string    `json:"title"`
	Detail   string    `json:"detail"`
	Issue    string    `json:"issue,omitempty"`
	FixedIn  string    `json:"fixedIn,omitempty"`
	Reports  int       `json:"reports"`
	Received time.Time `json:"received"`
}

func (s *service) statusOf(id string) (status, bool) {
	if !idRe.MatchString(id) {
		return status{}, false
	}
	t, ok := s.tickets.get(id)
	if !ok {
		return status{}, false
	}
	p, ok := s.problems.get(t.Problem)
	if !ok {
		return status{State: stateClosed, Title: "Closed", Detail: "This report was too old to act on and has been deleted.", Reports: 1, Received: t.Received}, true
	}
	out := status{State: p.State, FixedIn: p.FixedIn, Reports: p.Count, Received: t.Received}
	if p.Issue > 0 {
		out.Issue = fmt.Sprintf("https://github.com/%s/issues/%d", s.cfg.repo, p.Issue)
	}
	switch p.State {
	case stateWorking:
		out.Title, out.Detail = "Being worked on", "A fix is being written and reviewed."
	case statePerson:
		out.Title, out.Detail = "Waiting for a person", "This one needs a decision from a person before work can go on."
	case stateFixed:
		out.Title, out.Detail = "Fixed", "The fix is done and comes with the next update."
		if p.FixedIn != "" {
			out.Title, out.Detail = "Fixed in "+p.FixedIn, "Update DecompQuest to "+p.FixedIn+" or newer to get the fix."
		}
	case stateClosed:
		out.Title, out.Detail = "Closed without a change", "The issue page says why."
	default:
		out.State = "received"
		out.Title, out.Detail = "Received", "We have your report. Work on it has not started yet."
	}
	return out, true
}

func (s *service) byAge() []problem {
	var all []problem
	s.problems.each(func(_ string, p problem) { all = append(all, p) })
	sort.Slice(all, func(i, j int) bool { return all[i].Created.Before(all[j].Created) })
	return all
}

// expire deletes reports nobody could file for a long time, then rewrites the files so deleted text is really gone.
func (s *service) expire() error {
	s.reportMu.Lock()
	defer s.reportMu.Unlock()
	s.problems.drop(func(p problem) bool {
		return p.State == stateWaiting && s.now().Sub(p.Created) > keepUnfiled
	})
	if err := s.problems.compact(); err != nil {
		return err
	}
	return s.tickets.compact()
}
