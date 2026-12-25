package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"time"
)

// The community counter. Moved here from relay/main.go, without the link code and secret it used to need.

const (
	maxCountProjects = 64
	maxContributors  = 200000
	firstAllowance   = 500 // verified pieces accepted from a new id straight away
	dailyAllowance   = 200 // and this many more for every day since
	newIDsPerAddress = 3   // per day
)

var countIDRe = regexp.MustCompile(`^[a-z0-9]{20,64}$`)

type projCount struct {
	Verified int     `json:"verified"`
	Accepted int     `json:"accepted"`
	Percent  float64 `json:"percent"` // share of the game's code in the verified pieces
}

type countEntry struct {
	Projects map[string]projCount `json:"projects"`
	First    time.Time            `json:"first"`
	Updated  time.Time            `json:"updated"`
}

type gameTotal struct {
	Contributors int     `json:"contributors"`
	Verified     int     `json:"verified"`
	Accepted     int     `json:"accepted"`
	Percent      float64 `json:"percent"`
}

type totals struct {
	Contributors int                  `json:"contributors"`
	Verified     int                  `json:"verified"`
	Accepted     int                  `json:"accepted"`
	Games        map[string]gameTotal `json:"games"`
	Updated      time.Time            `json:"updated"`
}

func clampF(f, lo, hi float64) float64 {
	if f != f || f < lo { // NaN or low
		return lo
	}
	return min(f, hi)
}

// plausible drops unknown games and cuts numbers no real install could reach.
func (s *service) plausible(in map[string]projCount, first, now time.Time) map[string]projCount {
	budget := firstAllowance + dailyAllowance*int(now.Sub(first).Hours()/24)
	ids := make([]string, 0, len(in))
	for id := range in {
		if s.projects[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := map[string]projCount{}
	for _, id := range ids {
		p := in[id]
		p.Verified = max(0, min(p.Verified, budget))
		budget -= p.Verified
		p.Accepted = max(0, min(p.Accepted, p.Verified))
		p.Percent = clampF(p.Percent, 0, min(100, float64(p.Verified))) // one function is a small part of a game
		if p.Verified > 0 {
			out[id] = p
		}
	}
	return out
}

func (s *service) handleCount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       string               `json:"id"`
		Projects map[string]projCount `json:"projects"`
	}
	if !readJSON(w, r, 16<<10, &in) {
		return
	}
	if !countIDRe.MatchString(in.ID) || len(in.Projects) > maxCountProjects {
		fail(w, http.StatusBadRequest, "These totals are not in the expected form.")
		return
	}
	who := s.visitor(r)
	if !s.limits.Allow("count|"+who, 20, time.Hour) {
		fail(w, http.StatusTooManyRequests, "Too many updates from this network. Try again in an hour.")
		return
	}
	// Only a hash is stored: the random id cannot be read back from the data folder.
	sum := sha256.Sum256([]byte("decompquest-count|" + in.ID))
	key := hex.EncodeToString(sum[:])
	now := s.now().UTC()
	s.countMu.Lock()
	defer s.countMu.Unlock()
	old, known := s.counts.get(key)
	if !known {
		if s.counts.size() >= maxContributors || !s.limits.Allow("new|"+who, newIDsPerAddress, 24*time.Hour) {
			fail(w, http.StatusTooManyRequests, "Too many new installs from this network today. Try again tomorrow.")
			return
		}
		old.First = now
	}
	entry := countEntry{Projects: s.plausible(in.Projects, old.First, now), First: old.First, Updated: now}
	if err := s.counts.set(key, entry); err != nil {
		fail(w, http.StatusServiceUnavailable, "The totals could not be saved. Try again later.")
		return
	}
	s.cached = totals{}
	reply(w, http.StatusOK, s.totalsLocked(now))
}

func (s *service) totalsLocked(now time.Time) totals {
	if !s.cached.Updated.IsZero() && now.Sub(s.cached.Updated) < time.Minute {
		return s.cached
	}
	t := totals{Games: map[string]gameTotal{}, Updated: now.Truncate(time.Second)}
	s.counts.each(func(_ string, e countEntry) {
		if len(e.Projects) > 0 {
			t.Contributors++
		}
		for id, p := range e.Projects {
			g := t.Games[id]
			g.Contributors++
			g.Verified += p.Verified
			g.Accepted += p.Accepted
			g.Percent = min(100, g.Percent+p.Percent)
			t.Games[id] = g
			t.Verified += p.Verified
			t.Accepted += p.Accepted
		}
	})
	s.cached = t
	return t
}

func (s *service) handleTotals(w http.ResponseWriter, _ *http.Request) {
	s.countMu.Lock()
	t := s.totalsLocked(s.now().UTC())
	s.countMu.Unlock()
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(t)
}
