package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Set at build time with -ldflags "-X main.defaultRelay=..." etc.
var (
	version        = "0.1.0-preview-dev"
	previewBuild   = "true"
	handInBuild    = "false" // only the reviewed release build sets "true"; see docs/hand-in.md
	defaultRelay   = ""
	registryURL    = "https://raw.githubusercontent.com/sparecycles/sparecycles/main/registry/projects.json"
	projectHome    = "https://github.com/sparecycles/sparecycles"
	githubClientID = ""
)

func main() {
	if err := validateReleaseMetadata(); err != nil {
		fatalBox("DecompQuest could not verify this download: " + err.Error())
		os.Exit(1)
	}
	if updateBootstrap() {
		return
	}
	port := flag.Int("port", 6420, "local dashboard port")
	listen := flag.String("listen", "127.0.0.1", "address to listen on (Docker uses 0.0.0.0)")
	data := flag.String("data", "", "data folder (default: your user config folder)")
	background := flag.Bool("background", false, "start without opening a window")
	noWindow := flag.Bool("no-window", false, "never open a window (servers, Docker)")
	demo := flag.Bool("demo", false, "show saved state without doing any work (screenshots)")
	uninstall := flag.Bool("uninstall", false, "remove the installed app (Windows)")
	quiet := flag.Bool("quiet", false, "with --uninstall: do not ask")
	portable := flag.Bool("portable", false, "run from this folder without installing (Windows)")
	disableHandInFlag := flag.Bool("disable-hand-in", false, "verify work but never submit it (safe testing)")
	flag.Parse()
	if open, err := strconv.ParseBool(os.Getenv("DECOMPQUEST_UPDATE_DASHBOARD")); err == nil {
		*background = !open
		os.Unsetenv("DECOMPQUEST_UPDATE_DASHBOARD")
	}
	disableHandIn = handInBuild != "true" || *disableHandInFlag || os.Getenv("SPARECYCLES_DISABLE_HANDIN") == "1"
	if v := os.Getenv("SPARECYCLES_DATA"); v != "" && *data == "" {
		*data = v
	}
	if *data == "" {
		base, _ := os.UserConfigDir()
		*data = filepath.Join(base, "SpareCycles")
	}
	if abs, err := filepath.Abs(*data); err == nil {
		*data = abs // child processes run in other folders; every tool path must be absolute
	}
	dataDir = *data
	_ = os.MkdirAll(dataDir, 0o755)
	setupLog()
	if *uninstall {
		loadConfig()
		desktopUninstall(*quiet)
		return
	}
	// A plain double-click installs; any option means somebody started it on purpose from where it is.
	if flag.NFlag() == 0 && !*portable && os.Getenv("SPARECYCLES_DATA") == "" && !strings.HasSuffix(version, "-dev") && desktopInstall() {
		return
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/", *port)
	// already running? just show the window
	if resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(url + "api/ping"); err == nil {
		var pi struct {
			App string `json:"app"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&pi)
		resp.Body.Close()
		if pi.App == "sparecycles" {
			if !*noWindow && !*background {
				reopenDashboard(*port, url)
			}
			return
		}
		fatalBox(fmt.Sprintf("Another program is already using port %d. Close it, or start DecompQuest with --port.", *port))
		return
	}
	loadConfig()
	if message := recoverDesktopUpdate(); message != "" {
		logf("update recovery: %s", message)
		updateMu.Lock()
		updateState.Recovery = message
		updateMu.Unlock()
	}
	if v := os.Getenv("SPARECYCLES_WORKDIR"); v != "" && !getConfig().SetupDone {
		withConfig(func(c *Config) { c.WorkDir = v })
	}
	loadState()
	loadProjects()
	ln, err := net.Listen("tcp", net.JoinHostPort(*listen, strconv.Itoa(*port)))
	if err != nil {
		logf("listen: %v", err)
		fatalBox("DecompQuest could not start: " + err.Error())
		os.Exit(1)
	}
	listenAll = !isLoopbackHost(*listen)
	_ = os.Chmod(dataDir, 0o700)
	h := newMux()
	logf("DecompQuest %s on %s (data %s)", version, url, dataDir)
	fmt.Println("DecompQuest is running. Dashboard:", url)
	if listenAll {
		// Docker / home server: other machines need the key to control it.
		fmt.Printf("Open from another computer: http://<this-machine>:%d/?k=%s\n", *port, getConfig().LinkSecret)
	}
	if *demo {
		readCodexUsage = func(context.Context) (accountQuota, error) { return accountQuota{}, errors.New("not in demo mode") }
		startDemo()
	} else {
		go scheduler()
	}
	go prWatcher()
	if !*demo {
		go relayLoop(h)
	}
	go tunnelLoop(*port)
	go communityLoop()
	go diskSizer()
	go func() {
		for {
			time.Sleep(time.Hour) // also how fast a project we hold back stops everywhere
			loadProjects()
		}
	}()
	if !*noWindow {
		listenForReopen(*port, url)
		if !*background {
			go func() { time.Sleep(400 * time.Millisecond); openAppWindow(url) }()
		}
	}
	go func() { _ = http.Serve(ln, h) }()
	confirmUpdateStartup()
	if !*demo {
		go checkDesktopUpdate()
	}
	if *noWindow || os.Getenv("SPARECYCLES_NO_TRAY") != "" {
		select {}
	}
	runTray(url)
}

var listenAll bool

var (
	diskMu   sync.Mutex
	diskUsed int64
)

func diskSizer() {
	for {
		n := dirSizeBytes(getConfig().WorkDir)
		diskMu.Lock()
		diskUsed = n
		diskMu.Unlock()
		time.Sleep(60 * time.Second)
	}
}

func workDirSize() int64 {
	diskMu.Lock()
	defer diskMu.Unlock()
	return diskUsed
}

func startDemo() {
	stMu.Lock()
	defer stMu.Unlock()
	for _, p := range st.Pieces {
		if p.Status == "tricky" && p.Note == "Interrupted; will retry later" && p.Match < 100 && p.Match > 60 {
			p.Status, p.Note = "working", ""
		}
		if p.Status == "working" {
			live = Live{Mode: "working", PieceID: p.ID, Project: p.Project, Since: time.Now()}
		}
	}
}
