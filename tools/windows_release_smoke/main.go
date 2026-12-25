//go:build windows

// windows_release_smoke builds two throwaway releases with the real packager, signs them with a throwaway
// Windows certificate and a throwaway update key, then installs the first and updates it to the second.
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
	"time"

	"github.com/sparecycles/sparecycles/internal/releasemeta"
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

func quit() {
	req := must(http.NewRequest(http.MethodPost, "http://127.0.0.1:6420/api/quit", strings.NewReader("{}")))
	req.Header.Set("X-SC", "1")
	resp := must(http.DefaultClient.Do(req))
	resp.Body.Close()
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

	// A certificate only this machine trusts, made now and thrown away with the machine.
	thumbprint := run("powershell", "-NoProfile", "-Command", "$c = New-SelfSignedCertificate -Type CodeSigningCert -Subject 'CN=DecompQuest CI test, not a release' -CertStoreLocation Cert:\\CurrentUser\\My; $c.Thumbprint")
	var signed [2]string
	for i := range signed {
		out := filepath.Join(root, fmt.Sprintf("release-%d", i+1))
		run("python", "tools/package_release.py", "--version", fmt.Sprintf("v0.0.%d-ci", i+1), "--sequence", fmt.Sprint(i+1), "--public-key", key, "--out", out)
		built := filepath.Join(out, windowsAsset)
		copied := filepath.Join(root, fmt.Sprintf("to-sign-%d.exe", i+1))
		check(os.WriteFile(copied, must(os.ReadFile(built)), 0o755))
		// UnknownError is what Windows reports for a certificate it does not trust; the signature is still written.
		status := run("powershell", "-NoProfile", "-Command", fmt.Sprintf("$c = Get-Item Cert:\\CurrentUser\\My\\%s; Set-AuthenticodeSignature -FilePath '%s' -Certificate $c -HashAlgorithm SHA256 | Out-Null; (Get-AuthenticodeSignature '%s').SignerCertificate.Thumbprint", thumbprint, copied, copied))
		need(status == thumbprint, fmt.Sprintf("release %d carries a Windows signature", i+1), status)
		run("python", "tools/package_release.py", "--out", out, "--accept-signed-windows", copied)
		meta, err := releasemeta.Read(built)
		need(err == nil && meta.Sequence == uint64(i+1), fmt.Sprintf("release %d is still a valid DecompQuest release after signing", i+1), err)
		signed[i] = built
	}

	download := filepath.Join(root, "DecompQuest-download.exe")
	check(os.WriteFile(download, must(os.ReadFile(signed[0])), 0o755))
	check(start(download).Wait())
	need(waitVersion("0.0.1-ci"), "the signed release starts and installs itself", runningVersion())
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "DecompQuest")
	installed := filepath.Join(dir, "DecompQuest.exe")

	update(dir, installed, signed[1], "v0.0.2-ci", 2, private, false)
	need(waitVersion("0.0.2-ci"), "the installed app is updated in place and restarted", runningVersion())
	need(bytes.Equal(must(os.ReadFile(installed)), must(os.ReadFile(signed[1]))), "the installed file is exactly the signed update")
	need(!exists(installed+".previous") && !exists(installed+".update-journal.json"), "no update leftovers block the next one")
	entry := run("powershell", "-NoProfile", "-Command", `(Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\DecompQuest').DisplayVersion`)
	need(entry == "0.0.2-ci", "Installed apps shows the new version", entry)

	check(start(download).Wait())
	time.Sleep(2 * time.Second)
	need(runningVersion() == "0.0.2-ci" && bytes.Equal(must(os.ReadFile(installed)), must(os.ReadFile(signed[1]))), "opening the old download again does not undo the update")

	broken := filepath.Join(root, "broken.exe")
	check(os.WriteFile(broken, []byte("not a program"), 0o755))
	update(dir, installed, broken, "v0.0.3-ci", 3, private, true)
	need(waitVersion("0.0.2-ci"), "an update that cannot start is undone and the app comes back", runningVersion())
	need(bytes.Equal(must(os.ReadFile(installed)), must(os.ReadFile(signed[1]))), "the previous version is restored byte for byte")

	run(installed, "--uninstall", "--quiet")
	for i := 0; i < 120 && exists(dir); i++ {
		time.Sleep(500 * time.Millisecond)
	}
	need(!exists(dir), "uninstall removes the app, update leftovers included")
	_ = exec.Command("powershell", "-NoProfile", "-Command", "Remove-Item Cert:\\CurrentUser\\My\\"+thumbprint).Run()
	_ = os.RemoveAll(root)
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
		"parentPID": parent, "args": []string{}, "nonce": hex.EncodeToString(nonce)})), 0o600))
	was := sha256.Sum256(current)
	check(os.WriteFile(installed+".update-journal.json", must(json.Marshal(map[string]any{"envelope": envelope, "originalSHA256": hex.EncodeToString(was[:])})), 0o600))
	c := start(helper, "--decompquest-update-helper", job)
	quit()
	check(c.Wait())
	receipt := string(must(os.ReadFile(filepath.Join(staging, "result.txt"))))
	need(strings.HasPrefix(receipt, "Update installed") != fails, fmt.Sprintf("update helper reports the right result for %s", version), receipt)
}
