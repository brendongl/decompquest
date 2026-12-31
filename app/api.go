package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sparecycles/sparecycles/webui"
)

// isLoopbackHost: the Host header names this computer. Anything else (a LAN IP in Docker, a tunnel
// domain, or an attacker's DNS-rebinding domain) is treated as remote and needs the link key.
func isLoopbackHost(host string) bool {
	h := host
	if hh, _, err := net.SplitHostPort(host); err == nil {
		h = hh
	}
	h = strings.Trim(strings.ToLower(h), "[]")
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func isRemote(r *http.Request) bool {
	return r.Header.Get("X-SC-Remote") == "1" || r.Header.Get("Cf-Ray") != "" || r.Header.Get("Cf-Connecting-Ip") != "" ||
		!isLoopbackHost(r.Host) || (listenAll && !loopbackPeer(r.RemoteAddr))
}

// A network client chooses Host freely. A network-bound server must also check
// the socket peer, never X-Forwarded-For or another client-supplied header.
// Docker's published-port proxy is not loopback inside the container: those
// browsers use the same private control link as other LAN owners.
func loopbackPeer(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// viaInternet: came through the relay or a tunnel (as opposed to a direct LAN request to a Docker install).
func viaInternet(r *http.Request) bool {
	return r.Header.Get("X-SC-Remote") == "1" || r.Header.Get("Cf-Ray") != "" || r.Header.Get("Cf-Connecting-Ip") != ""
}

// sameOriginPost blocks cross-site requests from web pages the user visits (CSRF): every POST must carry
// the X-SC header (a custom header forces a CORS preflight, which we never approve) and, if the browser
// sends an Origin, it must be this dashboard's own.
func sameOriginPost(r *http.Request) bool {
	if r.Header.Get("X-SC") != "1" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && o != "null" {
		u, err := url.Parse(o)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

// canControl: local users always; remote viewers only with the link key (cookie set from ?k=).
func canControl(r *http.Request) bool {
	if !isRemote(r) {
		return true
	}
	c := getConfig()
	if c.LinkSecret == "" {
		return false
	}
	if ck, err := r.Cookie("sc_key"); err == nil && ck.Value == c.LinkSecret {
		return true
	}
	return r.URL.Query().Get("k") == c.LinkSecret || r.Header.Get("X-SC-Key") == c.LinkSecret
}

// canConfigure is stricter than canControl. A keyed browser on the same LAN may
// configure a Docker install, but a request forwarded through the internet may not.
func canConfigure(r *http.Request) bool {
	return canControl(r) && (!isRemote(r) || (!viaInternet(r) && listenAll))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func newMux() http.Handler {
	mux := http.NewServeMux()
	static := http.FileServer(http.FS(webui.FS))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if k := r.URL.Query().Get("k"); k != "" && k == getConfig().LinkSecret {
			http.SetCookie(w, &http.Cookie{Name: "sc_key", Value: k, Path: "/", MaxAge: 365 * 86400, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		}
		w.Header().Set("Cache-Control", "private, no-cache") // an update must reach browsers and proxies at once
		static.ServeHTTP(w, r)
	})

	get := func(path string, h func(w http.ResponseWriter, r *http.Request)) { mux.HandleFunc("GET "+path, h) }
	post := func(path string, localOnly bool, h func(w http.ResponseWriter, r *http.Request)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			if !sameOriginPost(r) {
				httpErr(w, 403, "DecompQuest blocked this request because it did not come from its own dashboard. Go back to the DecompQuest page and try the button there.")
				return
			}
			if !canControl(r) {
				httpErr(w, 403, "This page can only watch DecompQuest; it cannot change anything. Scan the QR code again or open the full private link from the computer to get the controls.")
				return
			}
			// Docker on a home server: the owner on the LAN (with the key) may run setup; the internet may not.
			if localOnly && !canConfigure(r) {
				httpErr(w, 403, "This setting can only be changed from the computer running DecompQuest, or from a private link on the same home network. Open DecompQuest there and try again.")
				return
			}
			h(w, r)
			// Closing a connection with part of the request unread resets it, and Windows then drops our answer.
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		})
	}

	get("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"app": "sparecycles", "version": version})
	})
	get("/api/state", func(w http.ResponseWriter, r *http.Request) {
		go freshenUsage() // somebody is looking at the numbers
		writeJSON(w, buildState(r))
	})
	get("/api/hardware", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"hw": scanHardware(getConfig().WorkDir), "limitMethod": limitMethod()})
	})
	get("/api/projects", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, allProjects()) })
	get("/api/provider", func(w http.ResponseWriter, r *http.Request) {
		if !canControl(r) { // it names the AI account
			httpErr(w, 403, "Only the owner of this DecompQuest can see the AI sign-in. Open the full private link to get the controls.")
			return
		}
		writeJSON(w, map[string]any{
			"claude": claudeStatus(), "codex": codexStatus(),
			"opencode": ProviderStatus{Installed: opencodeBin() != ""},
			"install":  map[string]InstallState{"claude": getInstall("claude"), "codex": getInstall("codex"), "opencode": getInstall("opencode")},
			"login":    loginState(),
		})
	})
	post("/api/provider/install", true, func(w http.ResponseWriter, r *http.Request) {
		if !beginUpdateActivity() {
			httpErr(w, 409, "Wait for the app update to finish before installing tools.")
			return
		}
		var in struct{ Provider string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		go func() {
			defer endUpdateActivity()
			switch in.Provider {
			case "claude":
				_ = installClaude()
			case "codex":
				_ = installCodex()
			case "opencode", "api":
				_ = installOpencode()
			}
		}()
		writeJSON(w, map[string]bool{"ok": true})
	})
	post("/api/provider/login", true, func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Provider string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if err := startLogin(in.Provider); err != nil {
			httpErr(w, 400, "DecompQuest could not start sign-in. Check that the selected AI app is installed, then try Sign in again. More detail: "+tail(err.Error(), 180))
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	post("/api/provider/code", true, func(w http.ResponseWriter, r *http.Request) {
		if !updateStartAllowed() {
			httpErr(w, 409, "Wait for the app update to finish before continuing sign-in.")
			return
		}
		var in struct{ Code string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		loginSendCode(in.Code)
		writeJSON(w, map[string]bool{"ok": true})
	})
	post("/api/config", true, func(w http.ResponseWriter, r *http.Request) {
		var patch map[string]json.RawMessage
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&patch); err != nil {
			httpErr(w, 400, "DecompQuest could not understand those settings, so nothing was changed. Reload the page and try saving again.")
			return
		}
		delete(patch, "installId")
		delete(patch, "linkSecret")
		delete(patch, "consentAt")   // only the notice's own tick may set this
		delete(patch, "shiftActive") // shift changes go through the Start/Pause endpoint
		if err := validateConfigPatch(patch); err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		for _, key := range []string{"claudeModel", "codexModel"} {
			if raw, ok := patch[key]; ok {
				var value string
				if json.Unmarshal(raw, &value) != nil || !validModel(value) {
					httpErr(w, 400, "That model name is not valid. Choose Auto or a model from the list; nothing was changed.")
					return
				}
			}
		}
		var autoStart *bool
		updateMu.Lock()
		defer updateMu.Unlock()
		changingWork := false
		if raw, ok := patch["workDir"]; ok {
			var requested string
			changingWork = json.Unmarshal(raw, &requested) != nil || requested != getConfig().WorkDir
		}
		if updateState.Installing || (changingWork && updateActivities > 0) {
			httpErr(w, 409, "Wait for the update, active work or file checks to finish before changing the work folder. Nothing was changed.")
			return
		}
		withConfig(func(c *Config) {
			b, _ := json.Marshal(c)
			var cur map[string]json.RawMessage
			_ = json.Unmarshal(b, &cur)
			for k, v := range patch {
				cur[k] = v
			}
			nb, _ := json.Marshal(cur)
			var nc Config
			if json.Unmarshal(nb, &nc) == nil {
				nc.IdleMinutes = 0 // legacy clients cannot re-enable idle gating
				nc.TimeFormat = normalizeTimeFormat(nc.TimeFormat)
				nc.CPUPct = clamp(nc.CPUPct, 5, 100)
				nc.RAMPct = clamp(nc.RAMPct, 5, 90)
				nc.ReservePct = clamp(nc.ReservePct, 0, 95)
				if _, ok := patch["autoStart"]; ok {
					v := nc.AutoStart
					autoStart = &v
				}
				*c = nc
			}
		})
		if autoStart != nil {
			_ = setAutoStart(*autoStart)
		}
		if _, ok := patch["workDir"]; ok {
			_ = os.MkdirAll(getConfig().WorkDir, 0o755)
		}
		writeJSON(w, getConfig().public())
	})
	registerUpdateRoutes(get, post)
	registerQuotaRoutes(post)
	registerSetupRoutes(post)
	registerDemoRoutes(get, post)
	registerMapRoutes(get, post)
	registerArtRoutes(get)
	registerHandInRoutes(get, post)
	registerReportRoutes(get, post)
	post("/api/folder/pick", true, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"path": pickFolder(getConfig().WorkDir)})
	})
	post("/api/library/start", true, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Path  string   `json:"path"`
			Paths []string `json:"paths"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in) != nil {
			httpErr(w, 400, "Enter a folder path.")
			return
		}
		if in.Path != "" {
			in.Paths = append(in.Paths, in.Path)
		}
		if err := startLibrary(in.Paths...); err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		writeJSON(w, libraryStatus())
	})
	post("/api/library/status", true, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, libraryStatus()) })
	post("/api/library/cancel", true, func(w http.ResponseWriter, r *http.Request) {
		libraryMu.Lock()
		if libraryCancel != nil {
			libraryCancel()
		}
		libraryMu.Unlock()
		writeJSON(w, libraryStatus())
	})
	post("/api/game/upload", true, func(w http.ResponseWriter, r *http.Request) {
		if !beginUpdateActivity() {
			httpErr(w, 409, "An update is being installed. Wait for DecompQuest to restart, then try again.")
			return
		}
		defer endUpdateActivity()
		id := r.URL.Query().Get("project")
		name := filepath.Base(r.URL.Query().Get("name"))
		p, ok := projectByID(id)
		if !ok {
			httpErr(w, 404, "DecompQuest no longer recognises that game project. Reload the page to get the newest game list, then choose the game again.")
			return
		}
		if !projectAvailable(p) {
			httpErr(w, 400, "DecompQuest cannot work on that project yet. Reload the page to see whether it is finished or which build support is still needed.")
			return
		}
		dir := projDir(p.ID)
		_ = os.MkdirAll(dir, 0o755)
		ext := strings.ToLower(filepath.Ext(name))
		if !gameExtension(name) && !archiveExtension(name) {
			httpErr(w, 400, "DecompQuest cannot use this file type. Choose a GameCube/Wii image (.iso, .rvz, .ciso, .gcm, .gcz, .wbfs, .wia, .nfs or .dol), an N64 ROM (.z64, .v64 or .n64), a PS2 ISO, ELF or serial-named executable, or a ZIP, RAR, 7z, TAR or gzip archive. The selected game still needs a supported build adapter and the exact required version. Other archive formats need to be extracted first. Your original files were not changed.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 20<<30)
		ext = importSuffix(name)
		f, err := os.CreateTemp(dir, ".upload-*"+ext)
		if err != nil {
			httpErr(w, 500, "DecompQuest could not start saving the uploaded game. Check that the work folder has free space and allows writing, then try again. More detail: "+tail(err.Error(), 180))
			return
		}
		dst := f.Name()
		defer os.Remove(dst)
		err = copyImport(r.Context(), f, r.Body, importBudget(dir))
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			httpErr(w, 500, "The game upload stopped before it finished. Keep this page open, check the connection to the DecompQuest computer, and choose the file again. More detail: "+tail(err.Error(), 180))
			return
		}
		res := checkGameFileContext(r.Context(), p, dst)
		res.Name = name
		_ = os.Remove(dst) // the extracted copy now lives in the project folder
		if res.OK {
			withConfig(func(c *Config) {
				found := false
				for i := range c.Projects {
					if c.Projects[i].ID == id {
						c.Projects[i].GameOK, c.Projects[i].GameFile, found = res.OK, name, true
					}
				}
				if !found {
					c.Projects = append(c.Projects, ProjectChoice{ID: id, Enabled: true, GameOK: res.OK, GameFile: name})
				}
			})
		}
		writeJSON(w, res)
	})
	post("/api/projects/select", true, func(w http.ResponseWriter, r *http.Request) {
		var in struct{ IDs []string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		withConfig(func(c *Config) {
			old := map[string]ProjectChoice{}
			for _, p := range c.Projects {
				old[p.ID] = p
			}
			c.Projects = nil
			for _, id := range in.IDs {
				p, ok := projectByID(id)
				if !ok || !projectAvailable(p) {
					continue
				}
				pc, had := old[id]
				if !had { // a game that is already here keeps its own switch: adding another must not restart a paused one
					pc = ProjectChoice{ID: id, Enabled: true}
				}
				c.Projects = append(c.Projects, pc)
			}
		})
		writeJSON(w, map[string]bool{"ok": true})
	})
	post("/api/project/toggle", false, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID      string
			Enabled bool
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		withConfig(func(c *Config) {
			for i := range c.Projects {
				if c.Projects[i].ID == in.ID {
					c.Projects[i].Enabled = in.Enabled
				}
			}
		})
		if in.Enabled {
			wakeShift()
		} else {
			stopRunner(in.ID)
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	post("/api/piece/retry", false, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID string `json:"id"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil {
			httpErr(w, 400, "Choose a piece to retry.")
			return
		}
		found := false
		withState(func() {
			for _, p := range st.Pieces {
				if p.ID == in.ID && p.Status == "tricky" && !p.Blocked {
					p.RetryRequested = true
					found = true
					break
				}
			}
		})
		if !found {
			httpErr(w, 404, "That piece is no longer waiting for a retry. Refresh the dashboard.")
			return
		}
		select {
		case shiftWake <- struct{}{}:
		default:
		}
		writeJSON(w, map[string]bool{"queued": true})
	})
	post("/api/shift", false, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Action string
			Hours  *float64
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch in.Action {
		case "start":
			if getConfig().ConsentAt == "" {
				httpErr(w, 409, consentNeeded)
				return
			}
			h := getConfig().ShiftHours
			if in.Hours != nil {
				h = *in.Hours
			}
			startShift(h)
		case "stop":
			stopShift("Paused by you")
		case "timer":
			if in.Hours != nil {
				h := *in.Hours
				withConfig(func(c *Config) { c.ShiftHours = h })
				active := getConfig().ShiftActive
				withState(func() {
					st.ShiftEnd = time.Time{}
					if active && h > 0 {
						st.ShiftEnd = time.Now().Add(time.Duration(h * float64(time.Hour)))
					}
				})
			}
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	post("/api/setup/finish", true, func(w http.ResponseWriter, r *http.Request) {
		if getConfig().ConsentAt == "" {
			httpErr(w, 409, consentNeeded)
			return
		}
		withConfig(func(c *Config) { c.SetupDone = true })
		startShift(getConfig().ShiftHours)
		go sendStats()
		writeJSON(w, map[string]bool{"ok": true})
	})
	post("/api/github/start", true, func(w http.ResponseWriter, r *http.Request) {
		if err := startDeviceFlow(); err != nil {
			httpErr(w, 400, "DecompQuest could not start GitHub sign-in. Check the internet connection and try again. More detail: "+tail(err.Error(), 180))
			return
		}
		writeJSON(w, deviceState())
	})
	get("/api/github", func(w http.ResponseWriter, r *http.Request) {
		if !canControl(r) { // the account name and a live sign-in code are for the owner only
			httpErr(w, 403, "Only the owner of this DecompQuest can see the GitHub sign-in. Open the full private link to get the controls.")
			return
		}
		writeJSON(w, map[string]any{"flow": deviceState(), "user": getConfig().GitHubUser, "configured": githubClientID != ""})
	})
	post("/api/quit", true, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]bool{"ok": true})
		go func() { time.Sleep(300 * time.Millisecond); stopShift("App closed"); closeAppWindow(); os.Exit(0) }()
	})
	return mux
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// public strips secrets before sending config to the browser.
func (c Config) public() Config {
	c.APIKey = mask(c.APIKey)
	c.GitHubToken = ""
	c.LinkSecret = ""
	return c
}

func mask(s string) string {
	if len(s) < 8 {
		if s == "" {
			return ""
		}
		return "••••"
	}
	return s[:4] + "••••" + s[len(s)-4:]
}

type ProjectView struct {
	Project
	Enabled  bool    `json:"enabled"`
	GameOK   bool    `json:"gameOk"`
	GameFile string  `json:"gameFile"`
	Selected bool    `json:"selected"`
	NowPct   float64 `json:"nowPct"`
	MyPct    float64 `json:"myPct"`
	Working  bool    `json:"working"`
	Mode     string  `json:"mode,omitempty"` // what its own line says while a shift is on
	Reason   string  `json:"reason,omitempty"`
	// Available projects run on this computer; the others say why not in plain words.
	Available bool   `json:"available"`
	Later     string `json:"later,omitempty"`
	// Partner: the team said yes to DecompQuest work, in public, and has not paused it. Shown first, with a star.
	Partner    bool   `json:"partner,omitempty"`
	PartnerURL string `json:"partnerUrl,omitempty"`
}

func buildState(r *http.Request) map[string]any {
	c := getConfig()
	stMu.Lock()
	pieces := make([]Piece, 0, len(st.Pieces))
	for i := len(st.Pieces) - 1; i >= 0; i-- {
		pieces = append(pieces, *st.Pieces[i])
		pieces[len(pieces)-1].Branch = "" // names the GitHub account
	}
	lv := live
	modes := map[string]Live{}
	for id, l := range lives {
		modes[id] = *l
	}
	lv.Log = append([]string(nil), live.Log...)
	wk, reset, spend, shiftEnd, shiftStart := st.WeeklyPct, st.ResetAt, st.SpendWeek, st.ShiftEnd, st.ShiftStart
	pace := st.Pace
	usageAt, usageProvider := st.UsageAt, st.UsageProvider
	if usageProvider != c.Provider {
		wk = -1
	}
	pp := map[string]float64{}
	for k, v := range st.ProjectPct {
		pp[k] = v
	}
	stMu.Unlock()

	my := map[string]float64{}
	var finished, accepted, waiting, thisWeek int
	for _, p := range pieces {
		if p.Status == "ready" || p.Status == "sent" || p.Status == "accepted" {
			my[p.Project] += p.GainPct
			finished++
			if time.Since(p.Updated) < 7*24*time.Hour {
				thisWeek++
			}
		}
		if p.Status == "accepted" {
			accepted++
		}
		if p.Status == "sent" { // shown as "waiting for review"; finished work still here has its own line
			waiting++
		}
	}
	var views []ProjectView
	sel := map[string]ProjectChoice{}
	for _, ch := range c.Projects {
		sel[ch.ID] = ch
	}
	for _, p := range allProjects() {
		ch, ok := sel[p.ID]
		available := projectAvailable(p)
		v := ProjectView{Project: p, Selected: ok && available, Enabled: ch.Enabled && available, GameOK: ch.GameOK, GameFile: ch.GameFile, NowPct: p.ProgressPct, MyPct: my[p.ID],
			Available: available, Later: laterReason(p)}
		if rules := policyFor(p); rules.agreed() && !rules.Paused {
			v.Partner, v.PartnerURL = true, rules.ConsentURL
		}
		if x, ok := pp[p.ID]; ok && x > 0 {
			v.NowPct = x
		}
		v.Mode, v.Reason = modes[p.ID].Mode, modes[p.ID].Reason
		v.Working = liveRank[v.Mode] > 1
		views = append(views, v)
	}
	sort.SliceStable(views, func(i, j int) bool { return views[i].Selected && !views[j].Selected })

	cpu, rss := procUsage(activePIDs())
	lim := currentLimits()
	remote, _ := remoteState()
	commMu.Lock()
	cm := comm
	commMu.Unlock()
	var timeLeft string
	if c.ShiftActive && !shiftEnd.IsZero() {
		timeLeft = fmtDur(time.Until(shiftEnd))
	}
	out := map[string]any{
		"config":   c.public(),
		"live":     lv,
		"pieces":   pieces,
		"fights":   currentFights(pieces),
		"pace":     pace,
		"projects": views,
		"stats": map[string]any{"finished": finished, "accepted": accepted, "waiting": waiting, "thisWeek": thisWeek,
			"myPct": my},
		"usage": map[string]any{"weeklyPct": wk, "resetAt": reset, "resetIn": fmtDur(time.Until(reset)), "spendWeek": spend, "observedAt": usageAt, "provider": usageProvider},
		"shift": map[string]any{"active": c.ShiftActive, "start": shiftStart, "end": shiftEnd, "timeLeft": timeLeft},
		"machine": map[string]any{"cpuPct": cpu, "cpuLimit": lim.CPUPct, "ramBytes": rss, "ramLimit": lim.RAMBytes,
			"diskUsedGB": float64(workDirSize()) / (1 << 30), "diskLimitGB": c.DiskGB, "diskFreeGB": freeGBAt(c.WorkDir),
			"method": limitMethod()},
		"remote":         map[string]any{"status": remote, "link": publicLink(c)},
		"community":      cm,
		"handInDisabled": disableHandIn,
		"handIn":         handInView(canControl(r)),
		"preview":        previewBuild == "true",
		"canControl":     canControl(r),
		"canConfigure":   canConfigure(r),
		"isRemote":       isRemote(r),
		"version":        version,
	}
	if canControl(r) {
		out["remote"].(map[string]any)["fullLink"] = fullLink(c)
	} else {
		// view-only visitors see progress, not the folder, account names or the AI's raw activity
		pc := out["config"].(Config)
		pc.WorkDir, pc.GitHubUser, pc.APIKey, pc.APIBase, pc.RelayURL, pc.LinkCode, pc.InstallID = "", "", "", "", "", "", ""
		pc.Projects = nil
		out["config"] = pc
		lv.Log = nil
		out["live"] = lv
		delete(out, "machine")
		out["machine"] = map[string]any{"cpuPct": 0.0, "cpuLimit": 0, "ramBytes": 0, "ramLimit": 0, "diskUsedGB": 0.0, "diskLimitGB": 0, "diskFreeGB": 0, "method": ""}
	}
	return out
}
