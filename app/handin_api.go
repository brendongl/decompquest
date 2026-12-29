package main

// What the dashboard shows about sending work, and the buttons that decide it.

import (
	"encoding/json"
	"net/http"
	"strings"
)

type handInProject struct {
	ID         string   `json:"id"`
	Game       string   `json:"game"`
	Repo       string   `json:"repo"`
	Code       string   `json:"code"` // see waitError; "" = nothing is waiting, "sending" = on its way
	Text       string   `json:"text"`
	URL        string   `json:"url,omitempty"`
	ConsentURL string   `json:"consentUrl,omitempty"`
	Rules      []string `json:"rules,omitempty"`
	MaxOpen    int      `json:"maxOpen"`
	Batch      int      `json:"batch"`
	Open       int      `json:"open"` // DecompQuest pull requests open now, -1 = not checked yet
	Ready      int      `json:"ready"`
	Sent       int      `json:"sent"`
	Changes    int      `json:"changes"`
	Accepted   int      `json:"accepted"`
	SaidYes    bool     `json:"saidYes"`
	Kept       bool     `json:"kept"`
}

type handInPiece struct {
	State string `json:"state"` // verified | waiting | sent | changes | accepted
	Text  string `json:"text"`
}

// handInView describes every project with chosen or finished work, and the state of each piece.
func handInView(owner bool) map[string]any {
	c, choice := getConfig(), loadChoices()
	count := map[string]*handInProject{}
	wanted := map[string]bool{}
	for _, ch := range c.Projects {
		wanted[ch.ID] = true
	}
	type row struct{ id, project, status, review string }
	var rows []row
	stMu.Lock()
	for _, pc := range st.Pieces {
		n := count[pc.Project]
		if n == nil {
			n = &handInProject{}
			count[pc.Project] = n
		}
		switch pc.Status {
		case "ready":
			n.Ready++
		case "sent":
			n.Sent++
			if pc.Review == "changes" {
				n.Changes++
			}
		case "accepted":
			n.Accepted++
		default:
			continue
		}
		wanted[pc.Project] = true
		rows = append(rows, row{pc.ID, pc.Project, pc.Status, pc.Review})
	}
	stMu.Unlock()

	projects, reasons := []handInProject{}, map[string]handInProject{}
	for _, p := range allProjects() {
		if !wanted[p.ID] {
			continue
		}
		rules := policyFor(p)
		v := handInProject{ID: p.ID, Game: p.Game, Repo: p.Repo, ConsentURL: rules.ConsentURL, Rules: rules.asks(), MaxOpen: rules.MaxOpen, Batch: rules.Batch,
			Open: -1, SaidYes: choice.saidYes(p, c.GitHubUser), Kept: !choice.Later[p.ID].IsZero()}
		if n := count[p.ID]; n != nil {
			v.Ready, v.Sent, v.Changes, v.Accepted = n.Ready, n.Sent, n.Changes, n.Accepted
		}
		if w, _ := lastOpenWork(p); !w.At.IsZero() {
			v.Open = len(w.decompQuest())
		}
		if gate := handInGate(p); gate != nil {
			v.Code, v.Text = gate.Code, gate.Text
		} else if v.Ready > 0 {
			v.Code, v.Text = "sending", "Getting ready to send."
			waitMu.Lock()
			if w := handWait[p.ID]; w != nil {
				v.Code, v.Text, v.URL = w.Code, w.Text, w.URL
			}
			waitMu.Unlock()
		}
		reasons[p.ID] = v
		projects = append(projects, v)
	}
	pieces := map[string]handInPiece{}
	waitMu.Lock()
	for _, r := range rows {
		x := handInPiece{State: r.status}
		switch {
		case r.status == "sent" && r.review == "changes":
			x = handInPiece{"changes", "The team asked for changes. Open the pull request to see what they need."}
		case r.status == "sent":
			x.Text = "Sent. The team looks at it when they have time."
		case r.status == "ready":
			v := reasons[r.project]
			x = handInPiece{"waiting", v.Text}
			if v.Code == "ask" || v.Code == "kept" || v.Code == "disabled" || v.Code == "consent" || v.Code == "" {
				x.State = "verified"
			} else if own := pieceWait[r.project][r.id]; own != "" && (v.Code == "claimed" || v.Code == "held" || v.Code == "gather") {
				x.Text = own
			}
		}
		pieces[r.id] = x
	}
	waitMu.Unlock()
	out := map[string]any{"disabled": disableHandIn, "configured": githubClientID != "", "projects": projects, "pieces": pieces, "user": "", "signedIn": false}
	if owner {
		out["user"], out["signedIn"] = c.GitHubUser, c.GitHubToken != ""
		out["flow"] = deviceState()
	}
	return out
}

// registerHandInRoutes adds the user's choices about sending work. Saying yes needs the same rights as
// other setup choices; keeping work here is always allowed for whoever controls the app.
func registerHandInRoutes(get getRoute, post postRoute) {
	type choice struct{ Project, Repo, User string }
	read := func(w http.ResponseWriter, r *http.Request) (choice, bool) {
		var in choice
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || strings.TrimSpace(in.Project) == "" {
			httpErr(w, 400, "Choose a game first. Nothing was sent or changed.")
			return in, false
		}
		if _, ok := projectByID(in.Project); !ok {
			httpErr(w, 404, "DecompQuest no longer knows that game. Reload the page and try again. Nothing was sent.")
			return in, false
		}
		return in, true
	}
	get("/api/handin", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, handInView(canControl(r))) })
	post("/api/handin/send", true, func(w http.ResponseWriter, r *http.Request) {
		in, ok := read(w, r)
		if !ok {
			return
		}
		if err := approveHandIn(in.Project, in.Repo, in.User); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		tryHandInSoon(in.Project)
		writeJSON(w, handInView(true))
	})
	post("/api/handin/keep", false, func(w http.ResponseWriter, r *http.Request) {
		in, ok := read(w, r)
		if !ok {
			return
		}
		if err := keepHandInHere(in.Project); err != nil {
			httpErr(w, 500, "DecompQuest could not save that choice. Check that the disk is not full, then try again.")
			return
		}
		writeJSON(w, handInView(true))
	})
	post("/api/github/signout", true, func(w http.ResponseWriter, r *http.Request) {
		withConfig(func(c *Config) { c.GitHubToken, c.GitHubUser = "", "" })
		devMu.Lock()
		dev = DeviceFlow{}
		devMu.Unlock()
		writeJSON(w, handInView(true))
	})
}
