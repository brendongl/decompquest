package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// serviceURL is the public report and totals service (service/). Empty = none in this build. Set for a release with
// -ldflags "-X main.serviceURL=https://…".
var serviceURL = ""

// serviceBase returns the service address without a trailing slash, or "" when there is none this app may use.
func serviceBase() string {
	u, err := url.Parse(strings.TrimRight(serviceURL, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Host))) {
		return ""
	}
	return u.String()
}

// callService makes one request with nothing about this install in it beyond the given body. connected is false when
// no connection was made, which is the only case in which the service certainly received nothing.
func callService(method, path string, in any) (code int, answer []byte, connected bool, err error) {
	base := serviceBase()
	if base == "" {
		return 0, nil, false, fmt.Errorf("this build has no report service")
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, nil, false, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, body)
	if err != nil {
		return 0, nil, false, err
	}
	var reached atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { reached.Store(true) },
	}))
	req.Header.Set("User-Agent", "DecompQuest")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, reached.Load(), err
	}
	defer resp.Body.Close()
	answer, err = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, answer, true, err
}

// ---------- opt-in community counter ----------

type countedProject struct {
	Verified int     `json:"verified"`
	Accepted int     `json:"accepted"`
	Percent  float64 `json:"percent"`
}

type countMessage struct {
	ID       string                    `json:"id"`
	Projects map[string]countedProject `json:"projects"`
}

// myCounts adds up this install's own finished work per public project.
func myCounts() map[string]countedProject {
	per, listed := map[string]countedProject{}, map[string]bool{}
	for _, p := range allProjects() {
		listed[p.ID] = true
	}
	stMu.Lock()
	defer stMu.Unlock()
	for _, pc := range st.Pieces {
		if !listed[pc.Project] || (pc.Status != "ready" && pc.Status != "sent" && pc.Status != "accepted") {
			continue
		}
		c := per[pc.Project]
		c.Verified++
		c.Percent += pc.GainPct
		if pc.Status == "accepted" {
			c.Accepted++
		}
		per[pc.Project] = c
	}
	return per
}

// counterID is a random number used only so the same install is not counted twice. It has nothing to do with the
// install id, the link code or the account, and it is not created before the user opts in.
func counterID() string {
	path := filepath.Join(dataDir, "counter-id")
	if b, err := os.ReadFile(path); err == nil && len(b) == 32 {
		return string(b)
	}
	id := randCode(32)
	if os.WriteFile(path, []byte(id), 0o600) != nil {
		return "" // without a lasting id this install would be counted again and again
	}
	return id
}

type Community struct {
	Known    bool               `json:"known"` // false = no totals to show
	Helpers  int                `json:"helpers"`
	Games    int                `json:"games"`
	Pieces   int                `json:"pieces"`
	Accepted int                `json:"accepted"`
	ByGame   map[string]float64 `json:"byGame"`
}

var (
	commMu sync.Mutex
	comm   Community
)

func setCommunity(c Community) { commMu.Lock(); comm = c; commMu.Unlock() }

// sendStats makes one request when the user has opted in, and none at all otherwise. The answer is the
// community's totals, so there is no separate request for those.
func sendStats() bool {
	c := getConfig()
	if !c.SetupDone || !c.StatsOptIn || serviceBase() == "" {
		return false
	}
	var code int
	var b []byte
	var err error
	if mine := myCounts(); len(mine) > 0 {
		id := counterID()
		if id == "" {
			return false
		}
		code, b, _, err = callService(http.MethodPost, "/v1/counts", countMessage{ID: id, Projects: mine})
	} else {
		code, b, _, err = callService(http.MethodGet, "/v1/totals", nil)
	}
	if err != nil || code != http.StatusOK {
		return false
	}
	var t struct {
		Contributors int `json:"contributors"`
		Verified     int `json:"verified"`
		Accepted     int `json:"accepted"`
		Games        map[string]struct {
			Percent float64 `json:"percent"`
		} `json:"games"`
	}
	if json.Unmarshal(b, &t) != nil {
		return false
	}
	out := Community{Known: true, Helpers: t.Contributors, Pieces: t.Verified, Accepted: t.Accepted, Games: len(t.Games), ByGame: map[string]float64{}}
	for id, g := range t.Games {
		out.ByGame[id] = g.Percent
	}
	setCommunity(out)
	return true
}

func communityLoop() {
	var next time.Time
	for {
		if !getConfig().StatsOptIn {
			setCommunity(Community{})
			next = time.Time{}
		} else if time.Now().After(next) {
			wait := 5 * time.Minute
			if sendStats() {
				wait = 30 * time.Minute
			}
			next = time.Now().Add(wait)
		}
		time.Sleep(5 * time.Second)
	}
}
