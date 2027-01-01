package main

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

var logger *log.Logger

func logf(format string, a ...any) {
	if logger != nil {
		logger.Printf(format, a...)
	}
}

func setupLog() {
	f, err := os.OpenFile(filepath.Join(dataDir, "sparecycles.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		logger = log.New(os.Stderr, "", log.LstdFlags)
		return
	}
	logger = log.New(f, "", log.LstdFlags)
	log.SetOutput(f) // the web server reports a crashed page here; a Windows app has nowhere else to show it
}

// openBrowser opens a normal browser tab.
func openBrowser(u string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = newCmd("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		c = newCmd("open", u)
	default:
		c = newCmd("xdg-open", u)
	}
	prepareCmdOS(c)
	_ = c.Start()
}

var appWindowMu sync.Mutex

// Quit and the update helper both need the browser profile released before
// the server exits. Ignore any more Open requests during shutdown.
func exitDesktop() {
	appWindowMu.Lock()
	closeAppWindow()
	os.Exit(0)
}

func windowProfile(u string) string {
	profile := filepath.Join(dataDir, "window")
	// Chromium hands new windows to the process already using the same profile.
	if runtime.GOOS == "windows" {
		if dashboard, err := url.Parse(u); err == nil && dashboard.Port() != "6420" {
			profile = filepath.Join(profile, "port-"+dashboard.Port())
		}
	}
	return profile
}

// openAppWindow shows the UI in an app-style window (Edge/Chrome --app), else a browser tab.
func openAppWindow(u string) {
	appWindowMu.Lock()
	defer appWindowMu.Unlock()
	if focusAppWindow() {
		return
	}
	profile := windowProfile(u)
	args := []string{"--app=" + u, "--user-data-dir=" + profile, "--window-size=900,820", "--no-first-run", "--no-default-browser-check"}
	var cands []string
	switch runtime.GOOS {
	case "windows":
		args = append(args, "--disable-background-mode")
		for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
			if base == "" {
				continue
			}
			cands = append(cands,
				filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`),
				filepath.Join(base, `Google\Chrome\Application\chrome.exe`))
		}
	case "darwin":
		cands = []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium"}
	default:
		for _, n := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge"} {
			if p, err := exec.LookPath(n); err == nil {
				cands = append(cands, p)
			}
		}
	}
	for _, c := range cands {
		if fileExists(c) {
			cmd := exec.Command(c, args...) // visible window: must not be hidden
			if err := cmd.Start(); err == nil {
				trackAppBrowser(cmd)
				return
			}
		}
	}
	openBrowser(u)
}

// pickFolder shows the OS folder picker; returns "" if unavailable/cancelled.
func pickFolder(start string) string {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		// UTF-8 output keeps names like José intact; the topmost owner stops the picker opening behind the app.
		ps := `[Console]::OutputEncoding = [Text.Encoding]::UTF8; Add-Type -AssemblyName System.Windows.Forms; ` +
			`$o = New-Object System.Windows.Forms.Form -Property @{TopMost = $true}; $f = New-Object System.Windows.Forms.FolderBrowserDialog; ` +
			`$f.Description = 'Choose a folder for DecompQuest'; $f.SelectedPath = '` + strings.ReplaceAll(start, "'", "''") + `'; ` +
			`if ($f.ShowDialog($o) -eq 'OK') { $f.SelectedPath }`
		c = newCmd("powershell", "-NoProfile", "-STA", "-Command", ps)
	case "darwin":
		c = newCmd("osascript", "-e", `POSIX path of (choose folder with prompt "Choose a folder for DecompQuest")`)
	default:
		if p, err := exec.LookPath("zenity"); err == nil {
			c = newCmd(p, "--file-selection", "--directory", "--filename="+start+"/")
		} else if p, err := exec.LookPath("kdialog"); err == nil {
			c = newCmd(p, "--getexistingdirectory", start)
		} else {
			return ""
		}
	}
	out, err := c.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// setAutoStart makes the app start (hidden) when the user logs in.
func setAutoStart(on bool) error {
	self, _ := os.Executable()
	switch runtime.GOOS {
	case "windows":
		key := `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
		if on {
			return newCmd("reg", "add", key, "/v", "SpareCycles", "/t", "REG_SZ", "/d", `"`+self+`" --background`, "/f").Run()
		}
		_ = newCmd("reg", "delete", key, "/v", "SpareCycles", "/f").Run()
	case "darwin":
		home, _ := os.UserHomeDir()
		p := filepath.Join(home, "Library", "LaunchAgents", "cafe.sparecycles.plist")
		if on {
			plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>Label</key><string>cafe.sparecycles</string>
<key>ProgramArguments</key><array><string>%s</string><string>--background</string></array>
<key>RunAtLoad</key><true/></dict></plist>`, self)
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			return os.WriteFile(p, []byte(plist), 0o644)
		}
		_ = os.Remove(p)
	default:
		cfgDir, _ := os.UserConfigDir()
		p := filepath.Join(cfgDir, "autostart", "sparecycles.desktop")
		if on {
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			return os.WriteFile(p, []byte("[Desktop Entry]\nType=Application\nName=DecompQuest\nExec=\""+self+"\" --background\nX-GNOME-Autostart-enabled=true\n"), 0o644)
		}
		_ = os.Remove(p)
	}
	return nil
}

func fmtDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h >= 24 {
		return fmt.Sprintf("%dd %dh", h/24, h%24)
	}
	return fmt.Sprintf("%dh %02dm", h, m)
}

func renameFile(a, b string) error { return renameRetry(a, b) }

// renameRetry waits out the moment a Windows virus scanner holds a freshly written file or folder open.
// Elsewhere it is a plain rename.
func renameRetry(a, b string) error {
	for i := 0; ; i++ {
		err := os.Rename(a, b)
		if err == nil || i >= 25 || !fileBusy(err) {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// removeTree is os.RemoveAll with the same patience.
func removeTree(p string) error {
	for i := 0; ; i++ {
		err := os.RemoveAll(p)
		if err == nil || i >= 25 || !fileBusy(err) {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func chmodX(p string) error { return os.Chmod(p, 0o755) }

func trayTick() <-chan time.Time { return time.After(3 * time.Second) }

// blockedByWindows explains a build that failed because Windows refused to run one of its tools.
func blockedByWindows(problem string, strict bool) string {
	if !strict || !(strings.Contains(problem, "Application Control") || strings.Contains(problem, "4551") || strings.Contains(problem, "11c7")) {
		return ""
	}
	return "Windows blocked one of this game's original build tools, so the shift is paused. The Windows setting Smart App Control only allows programs it already knows, and these compilers are 20 years old. Nothing was changed or handed in. DecompQuest cannot work on this PC while that setting is on; you can see it in Windows Security, under App & browser control."
}

// newCmd builds a child process that never pops a console window on Windows (the app has no console).
func newCmd(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	prepareCmdOS(c)
	return c
}
