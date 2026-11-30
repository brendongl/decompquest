package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// The online link works by the app connecting OUT to a shared relay and long-polling for requests.
// Nothing on the user's computer is opened to the internet.

type relayReq struct {
	ID     string            `json:"id"`
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Header map[string]string `json:"header"`
	Body   string            `json:"body"` // base64
}

var (
	remoteMu     sync.Mutex
	remoteStatus = "off"
	tunnelURL    string
)

func setRemote(s string) { remoteMu.Lock(); remoteStatus = s; remoteMu.Unlock() }

func remoteState() (string, string) {
	remoteMu.Lock()
	defer remoteMu.Unlock()
	return remoteStatus, tunnelURL
}

func publicLink(c Config) string {
	switch c.RemoteMode {
	case "relay":
		return strings.TrimRight(c.RelayURL, "/") + "/s/" + c.LinkCode
	case "tunnel":
		_, t := remoteState()
		return t
	}
	return ""
}

// fullLink includes the key that allows controlling (not just viewing) the dashboard.
func fullLink(c Config) string {
	l := publicLink(c)
	if l == "" {
		return ""
	}
	return l + "/?k=" + c.LinkSecret
}

func relayLoop(h http.Handler) {
	client := &http.Client{Timeout: 40 * time.Second}
	for {
		c := getConfig()
		if !c.SetupDone || c.RemoteMode != "relay" || c.RelayURL == "" {
			setRemote("off")
			time.Sleep(5 * time.Second)
			continue
		}
		u := strings.TrimRight(c.RelayURL, "/") + "/api/agent/poll?code=" + c.LinkCode
		preq, _ := http.NewRequest("GET", u, nil)
		preq.Header.Set("X-SC-Secret", c.LinkSecret)
		resp, err := client.Do(preq)
		if err != nil {
			setRemote("Phone link offline: Spare Cycles cannot reach the link server. The computer dashboard still works. Check the internet connection; it will keep trying automatically.")
			time.Sleep(15 * time.Second)
			continue
		}
		if resp.StatusCode == 204 {
			resp.Body.Close()
			setRemote("online")
			continue
		}
		if resp.StatusCode != 200 {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			setRemote("Phone link offline: the link server rejected the connection. The computer dashboard still works. Spare Cycles will try again automatically. More detail: " + tail(strings.TrimSpace(string(b)), 160))
			time.Sleep(30 * time.Second)
			continue
		}
		var reqs []relayReq
		_ = json.NewDecoder(resp.Body).Decode(&reqs)
		resp.Body.Close()
		setRemote("online")
		for _, rq := range reqs {
			go answerRelay(h, c, rq)
		}
	}
}

func answerRelay(h http.Handler, c Config, rq relayReq) {
	defer func() { _ = recover() }() // a bad request from the relay must never crash the app
	if !strings.HasPrefix(rq.Path, "/") || (rq.Method != "GET" && rq.Method != "POST" && rq.Method != "HEAD") {
		return
	}
	body, _ := base64.StdEncoding.DecodeString(rq.Body)
	r := httptest.NewRequest(rq.Method, rq.Path, bytes.NewReader(body))
	for k, v := range rq.Header {
		r.Header.Set(k, v)
	}
	r.Header.Set("X-SC-Remote", "1") // set here, never trusted from the network
	r.Host = "127.0.0.1"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	out := map[string]any{
		"id": rq.ID, "status": w.Code, "contentType": w.Header().Get("Content-Type"),
		"setCookie": w.Header().Get("Set-Cookie"), "location": w.Header().Get("Location"),
		"body": base64.StdEncoding.EncodeToString(w.Body.Bytes()),
	}
	b, _ := json.Marshal(out)
	u := strings.TrimRight(c.RelayURL, "/") + "/api/agent/reply?code=" + c.LinkCode
	req, _ := http.NewRequest("POST", u, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-SC-Secret", c.LinkSecret)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err == nil {
		resp.Body.Close()
	}
}

// ---------- Cloudflare quick tunnel (no account, random trycloudflare.com URL) ----------

var tryRe = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

func tunnelLoop(port int) {
	for {
		c := getConfig()
		if !c.SetupDone || c.RemoteMode != "tunnel" {
			time.Sleep(5 * time.Second)
			continue
		}
		bin, err := ensureCloudflared()
		if err != nil {
			setRemote("Phone link offline: Spare Cycles could not set up the tunnel tool. Check the internet connection and free disk space; it will try again. More detail: " + tail(err.Error(), 160))
			time.Sleep(time.Minute)
			continue
		}
		setRemote("starting tunnel")
		cmd := newCmd(bin, "tunnel", "--no-autoupdate", "--url", fmt.Sprintf("http://127.0.0.1:%d", port))
		prepareCmdOS(cmd)
		pr, _ := cmd.StderrPipe()
		if err := cmd.Start(); err != nil {
			setRemote("Phone link offline: the tunnel could not start. The computer dashboard still works. Spare Cycles will try again in one minute. More detail: " + tail(err.Error(), 160))
			time.Sleep(time.Minute)
			continue
		}
		go func() {
			sc := bufio.NewScanner(pr)
			for sc.Scan() {
				if u := tryRe.FindString(sc.Text()); u != "" {
					remoteMu.Lock()
					tunnelURL, remoteStatus = u, "online"
					remoteMu.Unlock()
				}
			}
		}()
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
	wait:
		for {
			select {
			case <-done:
				break wait
			case <-time.After(5 * time.Second):
				if getConfig().RemoteMode != "tunnel" {
					killTree(cmd)
					<-done
					break wait
				}
			}
		}
		remoteMu.Lock()
		tunnelURL = ""
		remoteMu.Unlock()
		setRemote("off")
		time.Sleep(5 * time.Second)
	}
}

func ensureCloudflared() (string, error) {
	dst := filepath.Join(toolsDir(), "bin", exe("cloudflared"))
	if fileExists(dst) {
		return dst, nil
	}
	if p, err := exec.LookPath("cloudflared"); err == nil {
		return p, nil
	}
	arch := map[string]string{"amd64": "amd64", "arm64": "arm64"}[runtime.GOARCH]
	var want string
	switch runtime.GOOS {
	case "windows":
		want = "cloudflared-windows-" + arch + ".exe"
	case "darwin":
		want = "cloudflared-darwin-" + arch + ".tgz"
	default:
		want = "cloudflared-linux-" + arch
	}
	_, url, err := githubAsset("cloudflare/cloudflared", func(n string) bool { return n == want })
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(want, ".tgz") {
		tmp := filepath.Join(toolsDir(), "dl", want)
		if err := download(url, tmp); err != nil {
			return "", err
		}
		tgz := strings.TrimSuffix(tmp, ".tgz") + ".tar.gz"
		_ = renameFile(tmp, tgz)
		if err := extract(tgz, filepath.Join(toolsDir(), "bin")); err != nil {
			return "", err
		}
		return dst, nil
	}
	if err := download(url, dst); err != nil {
		return "", err
	}
	_ = chmodX(dst)
	return dst, nil
}

// ---------- opt-in community stats (counts only) ----------

func sendStats() {
	c := getConfig()
	if !c.SetupDone || !c.StatsOptIn || c.RelayURL == "" {
		return
	}
	type pstat struct {
		Finished int     `json:"finished"`
		Accepted int     `json:"accepted"`
		GainPct  float64 `json:"gainPct"`
	}
	per := map[string]*pstat{}
	stMu.Lock()
	for _, pc := range st.Pieces {
		if pc.Status != "sent" && pc.Status != "accepted" { // only work actually handed in counts
			continue
		}
		s := per[pc.Project]
		if s == nil {
			s = &pstat{}
			per[pc.Project] = s
		}
		s.Finished++
		s.GainPct += pc.GainPct
		if pc.Status == "accepted" {
			s.Accepted++
		}
	}
	stMu.Unlock()
	b, _ := json.Marshal(map[string]any{"installId": c.InstallID, "code": c.LinkCode, "secret": c.LinkSecret, "projects": per})
	resp, err := http.Post(strings.TrimRight(c.RelayURL, "/")+"/api/stats", "application/json", bytes.NewReader(b))
	if err == nil {
		resp.Body.Close()
	}
}

type Community struct {
	Helpers int     `json:"helpers"`
	Games   int     `json:"games"`
	GainPct float64 `json:"gainPct"`
	Pieces  int     `json:"pieces"`
}

var (
	commMu sync.Mutex
	comm   Community
)

func communityLoop() {
	for {
		c := getConfig()
		if c.SetupDone && c.RelayURL != "" {
			if b, err := fetchURL(strings.TrimRight(c.RelayURL, "/") + "/api/community"); err == nil {
				var x Community
				if json.Unmarshal(b, &x) == nil {
					commMu.Lock()
					comm = x
					commMu.Unlock()
				}
			}
			sendStats()
		}
		time.Sleep(30 * time.Minute)
	}
}
