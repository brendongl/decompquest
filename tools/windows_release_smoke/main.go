//go:build windows

// windows_release_smoke builds two throwaway releases with the real packager, installs the first from a file
// marked as downloaded, and updates it to the second: once unsigned, once with a throwaway Windows signature.
// It changes the current user's profile and certificate store: run it only on a throwaway machine.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/sparecycles/sparecycles/internal/releasemeta"
	"golang.org/x/sys/windows"
)

const windowsAsset = "DecompQuest-windows-x64-experimental.exe"

func must[T any](v T, err error) T {
	check(err)
	return v
}

func check(err error) {
	if err != nil {
		fmt.Println("FAIL", err)
		os.Exit(1)
	}
}

func need(ok bool, text string, detail ...any) {
	if !ok {
		check(fmt.Errorf("%s %v", text, detail))
	}
	fmt.Println("PASS", text)
}

func run(name string, args ...string) string {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		check(fmt.Errorf("%s %v: %v\n%s", name, args, err, out))
	}
	return strings.TrimSpace(string(out))
}

func runningVersion() string {
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Get("http://127.0.0.1:6420/api/ping")
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var ping struct{ Version string }
	_ = json.NewDecoder(resp.Body).Decode(&ping)
	return ping.Version
}

func waitVersion(want string) bool {
	for i := 0; i < 240; i++ {
		if runningVersion() == want {
			return true
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false
}

// Count actual windows, including duplicates hosted by the same browser PID.
var user32 = windows.NewLazySystemDLL("user32.dll")
var countDashboard = syscall.NewCallback(func(h uintptr, found *[]uintptr) uintptr {
	if visible, _, _ := user32.NewProc("IsWindowVisible").Call(h); visible != 0 {
		var title [256]uint16
		user32.NewProc("GetWindowTextW").Call(h, uintptr(unsafe.Pointer(&title[0])), 256)
		if syscall.UTF16ToString(title[:]) == "DecompQuest" {
			*found = append(*found, h)
		}
	}
	return 1
})

func dashboards() []uintptr {
	var found []uintptr
	user32.NewProc("EnumWindows").Call(countDashboard, uintptr(unsafe.Pointer(&found)))
	return found
}

func oneDashboard() uintptr {
	for i := 0; i < 240; i++ {
		if found := dashboards(); len(found) != 0 {
			need(len(found) == 1, "exactly one dashboard window is open", found)
			return found[0]
		}
		time.Sleep(250 * time.Millisecond)
	}
	check(fmt.Errorf("dashboard window did not open"))
	return 0
}

func needDestroyed(h uintptr) {
	valid, _, _ := user32.NewProc("IsWindow").Call(h)
	need(valid == 0, "the previous dashboard window was destroyed")
}

func quit() {
	req := must(http.NewRequest(http.MethodPost, "http://127.0.0.1:6420/api/quit", strings.NewReader("{}")))
	req.Header.Set("X-SC", "1")
	resp := must(http.DefaultClient.Do(req))
	resp.Body.Close()
}

func openAfterLogin(installed, version string) (*exec.Cmd, uintptr) {
	server := start(installed, "--background")
	need(waitVersion(version), "the login command starts the server in the background")
	time.Sleep(time.Second)
	need(len(dashboards()) == 0, "login keeps the window closed")
	open(installed, false)
	return server, oneDashboard()
}

// start runs a program from its own folder without tying it to this one.
func start(path string, args ...string) *exec.Cmd {
	c := exec.Command(path, args...)
	c.Dir = filepath.Dir(path)
	check(c.Start())
	return c
}

func main() {
	os.Unsetenv("PSModulePath") // set by the hosted machine's PowerShell 7; breaks Windows PowerShell
	if os.Getenv("CI") == "" {
		check(fmt.Errorf("this changes the current user's profile; it is meant for a throwaway test machine"))
	}
	root := must(os.MkdirTemp("", "dq-release-"))
	root = must(filepath.EvalSymlinks(root))
	public, private, err := ed25519.GenerateKey(rand.Reader)
	check(err)
	key := base64.StdEncoding.EncodeToString(public)

	var releases [2]string
	for i := range releases {
		out := filepath.Join(root, fmt.Sprintf("release-%d", i+1))
		run("python", "tools/package_release.py", "--version", fmt.Sprintf("v0.0.%d-ci", i+1), "--sequence", fmt.Sprint(i+1), "--public-key", key, "--out", out)
		releases[i] = filepath.Join(out, windowsAsset)
	}
	fmt.Println("--- unsigned release, as downloaded with Edge")
	lifecycle(root, releases, private)

	// The same with a Windows signature, from a certificate made now and thrown away with the machine.
	thumbprint := run("powershell", "-NoProfile", "-Command", "$c = New-SelfSignedCertificate -Type CodeSigningCert -Subject 'CN=DecompQuest CI test, not a release' -CertStoreLocation Cert:\\CurrentUser\\My; $c.Thumbprint")
	for i, built := range releases {
		copied := filepath.Join(root, fmt.Sprintf("to-sign-%d.exe", i+1))
		check(os.WriteFile(copied, must(os.ReadFile(built)), 0o755))
		signer := run("powershell", "-NoProfile", "-Command", fmt.Sprintf("$c = Get-Item Cert:\\CurrentUser\\My\\%s; Set-AuthenticodeSignature -FilePath '%s' -Certificate $c -HashAlgorithm SHA256 | Out-Null; (Get-AuthenticodeSignature '%s').SignerCertificate.Thumbprint", thumbprint, copied, copied))
		need(signer == thumbprint, fmt.Sprintf("release %d carries a Windows signature", i+1), signer)
		run("python", "tools/package_release.py", "--out", filepath.Dir(built), "--accept-signed-windows", copied)
		meta, err := releasemeta.Read(built)
		need(err == nil && meta.Sequence == uint64(i+1), fmt.Sprintf("release %d is still a valid DecompQuest release after signing", i+1), err)
	}
	fmt.Println("--- the same release with a Windows signature")
	lifecycle(root, releases, private)
	_ = exec.Command("powershell", "-NoProfile", "-Command", "Remove-Item Cert:\\CurrentUser\\My\\"+thumbprint).Run()
	_ = os.RemoveAll(root)
}

// marked reports whether Windows would treat the file as coming from the internet, and so warn about it.
func marked(path string) bool { return exists(path + ":Zone.Identifier") }

// open does what double-clicking does. approved stands for the user having pressed "Run anyway".
func open(path string, approved bool) {
	c := exec.Command("cmd", "/d", "/c", "start", "", path)
	c.Dir = filepath.Dir(path)
	if approved {
		c.Env = append(os.Environ(), "SEE_MASK_NOZONECHECKS=1")
	}
	check(c.Run())
}

func lifecycle(root string, releases [2]string, private ed25519.PrivateKey) {
	download := filepath.Join(root, "DecompQuest-download.exe")
	check(os.WriteFile(download, must(os.ReadFile(releases[0])), 0o755))
	check(os.WriteFile(download+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\nHostUrl=https://github.com/\r\n"), 0o644))
	need(marked(download), "the download carries the mark a browser gives it")
	open(download, true)
	need(waitVersion("0.0.1-ci"), "after 'Run anyway' the app installs itself and starts", runningVersion())
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "DecompQuest")
	installed := filepath.Join(dir, "DecompQuest.exe")
	need(!marked(installed), "the installed copy has no such mark")
	quit()
	need(waitVersion(""), "the app closes")
	open(installed, false)
	need(waitVersion("0.0.1-ci"), "the installed copy opens from Windows with no approval step", runningVersion())
	oneDashboard()
	quit()
	need(waitVersion(""), "the foreground instance exits before login")

	server, before := openAfterLogin(installed, "0.0.1-ci")
	// Simulate a crash or an older release exiting without closing Chromium.
	check(server.Process.Kill())
	_ = server.Wait()
	need(waitVersion("") && oneDashboard() == before, "the dashboard survived the old server")
	server = start(installed, "--background")
	need(waitVersion("0.0.1-ci"), "the server restarts with the same browser profile")
	open(installed, false)
	time.Sleep(4 * time.Second)
	need(oneDashboard() == before, "Open finds the surviving window without creating a duplicate")
	update(dir, installed, releases[1], "v0.0.2-ci", 2, private, false)
	check(server.Wait())
	need(waitVersion("0.0.2-ci"), "the installed app is updated in place and restarted", runningVersion())
	needDestroyed(before)
	after := oneDashboard()
	open(installed, false)
	time.Sleep(4 * time.Second)
	need(oneDashboard() == after, "opening the updated app again keeps the same window")
	need(bytes.Equal(must(os.ReadFile(installed)), must(os.ReadFile(releases[1]))), "the installed file is exactly the new release")
	need(!marked(installed), "the updated copy has no mark either")
	need(!exists(installed+".previous") && !exists(installed+".update-journal.json"), "no update leftovers block the next one")
	entry := run("powershell", "-NoProfile", "-Command", `(Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\DecompQuest').DisplayVersion`)
	need(entry == "0.0.2-ci", "Installed apps shows the new version", entry)
	quit()
	need(waitVersion(""), "the updated app closes")
	needDestroyed(after)
	need(len(dashboards()) == 0, "Quit leaves no dashboard after an update")
	open(installed, false)
	need(waitVersion("0.0.2-ci"), "the updated copy opens from Windows with no approval step", runningVersion())

	open(download, true)
	time.Sleep(4 * time.Second)
	need(runningVersion() == "0.0.2-ci" && bytes.Equal(must(os.ReadFile(installed)), must(os.ReadFile(releases[1]))), "opening the old download again does not undo the update")
	oneDashboard()
	quit()
	need(waitVersion(""), "the updated foreground instance exits before login")
	server, before = openAfterLogin(installed, "0.0.2-ci")

	broken := filepath.Join(root, "broken.exe")
	check(os.WriteFile(broken, []byte("not a program"), 0o755))
	update(dir, installed, broken, "v0.0.3-ci", 3, private, true)
	check(server.Wait())
	need(waitVersion("0.0.2-ci"), "an update that cannot start is undone and the app comes back", runningVersion())
	needDestroyed(before)
	oneDashboard()
	need(bytes.Equal(must(os.ReadFile(installed)), must(os.ReadFile(releases[1]))), "the previous version is restored byte for byte")

	run(installed, "--uninstall", "--quiet")
	for i := 0; i < 120 && exists(dir); i++ {
		time.Sleep(500 * time.Millisecond)
	}
	need(!exists(dir), "uninstall removes the app, update leftovers included")
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// update hands the app's own update helper a signed update, the way the running app does after a download.
// Fetching it from GitHub is the only part left out: these releases are never published.
func update(dir, installed, candidate, version string, sequence int, key ed25519.PrivateKey, fails bool) {
	b := must(os.ReadFile(candidate))
	sum := sha256.Sum256(b)
	payload := must(json.Marshal(map[string]any{"version": version, "sequence": sequence, "expires": time.Now().Add(time.Hour).UTC(),
		"assets": []any{map[string]any{"os": "windows", "arch": "amd64", "size": len(b), "sha256": hex.EncodeToString(sum[:]),
			"url": "https://github.com/brendongl/decompquest/releases/download/" + version + "/" + windowsAsset}}}))
	envelope := must(json.Marshal(map[string]string{"payload": base64.StdEncoding.EncodeToString(payload),
		"signature": base64.StdEncoding.EncodeToString(ed25519.Sign(key, payload))}))
	current := must(os.ReadFile(installed))
	staging := must(os.MkdirTemp(dir, "decompquest-updater-"))
	staged, helper, job := filepath.Join(staging, "candidate"), filepath.Join(staging, "updater.exe"), filepath.Join(staging, "job.json")
	check(os.WriteFile(staged, b, 0o600))
	check(os.WriteFile(helper, current, 0o700))
	nonce := make([]byte, 32)
	must(io.ReadFull(rand.Reader, nonce))
	pid := run("powershell", "-NoProfile", "-Command", "(Get-NetTCPConnection -LocalPort 6420 -State Listen).OwningProcess")
	var parent int
	must(fmt.Sscan(pid, &parent))
	check(os.WriteFile(job, must(json.Marshal(map[string]any{"executable": installed, "candidate": staged, "envelope": envelope,
		"parentPID": parent, "args": []string{"--background"}, "windowOpen": len(dashboards()) == 1, "nonce": hex.EncodeToString(nonce)})), 0o600))
	was := sha256.Sum256(current)
	check(os.WriteFile(installed+".update-journal.json", must(json.Marshal(map[string]any{"envelope": envelope, "originalSHA256": hex.EncodeToString(was[:])})), 0o600))
	c := start(helper, "--decompquest-update-helper", job)
	quit()
	check(c.Wait())
	receipt := string(must(os.ReadFile(filepath.Join(staging, "result.txt"))))
	need(strings.HasPrefix(receipt, "Update installed") != fails, fmt.Sprintf("update helper reports the right result for %s", version), receipt)
}
