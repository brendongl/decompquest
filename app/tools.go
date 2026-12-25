package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Everything the app downloads lives in <dataDir>/tools. Nothing is installed system-wide,
// except Claude Code, which uses Anthropic's own installer (it installs into the user's home).

func toolsDir() string { return filepath.Join(dataDir, "tools") }

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func venvBin(name string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(toolsDir(), "venv", "Scripts", exe(name))
	}
	return filepath.Join(toolsDir(), "venv", "bin", name)
}

// toolEnv puts our tools first on PATH for every child process.
func toolEnv() []string {
	sep := string(os.PathListSeparator)
	dirs := []string{filepath.Dir(venvBin("python")), filepath.Join(toolsDir(), "bin")}
	if runtime.GOOS == "windows" {
		dirs = append(dirs, filepath.Join(toolsDir(), "git", "cmd"))
	}
	home, _ := os.UserHomeDir()
	dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	return []string{"PATH=" + strings.Join(dirs, sep) + sep + os.Getenv("PATH")}
}

func findTool(name string) string {
	for _, p := range []string{filepath.Join(toolsDir(), "bin", exe(name)), venvBin(name)} {
		if fileExists(p) {
			return p
		}
	}
	home, _ := os.UserHomeDir()
	if p := filepath.Join(home, ".local", "bin", exe(name)); fileExists(p) {
		return p
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// ---------- progress shown in the UI while installing ----------

type InstallState struct {
	Step  string `json:"step"`
	Error string `json:"error,omitempty"`
	Done  bool   `json:"done"`
}

var (
	instMu sync.Mutex
	inst   = map[string]*InstallState{}
)

func setInstall(key, step string, err error, done bool) {
	instMu.Lock()
	defer instMu.Unlock()
	s := &InstallState{Step: step, Done: done}
	if err != nil {
		name := map[string]string{"claude": "Claude", "codex": "Codex", "opencode": "the API-key helper", "buildtools": "the game-building tools"}[key]
		if name == "" {
			name = "this tool"
		}
		s.Error = "DecompQuest could not finish setting up " + name + ". Check the internet connection and free disk space, then press the setup button again. More detail: " + tail(err.Error(), 180)
	}
	inst[key] = s
	logf("install %s: %s %v", key, step, err)
}

func getInstall(key string) InstallState {
	instMu.Lock()
	defer instMu.Unlock()
	if s, ok := inst[key]; ok {
		return *s
	}
	return InstallState{}
}

// ---------- GitHub release downloads ----------

var httpc = &http.Client{Timeout: 30 * time.Minute}

func githubAsset(repo string, match func(string) bool) (string, string, error) {
	return githubAssetContext(context.Background(), repo, match)
}

func githubAssetContext(ctx context.Context, repo string, match func(string) bool) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+repo+"/releases/latest", nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "SpareCycles")
	resp, err := httpc.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("release lookup failed: %s", resp.Status)
	}
	var rel struct {
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", "", err
	}
	for _, a := range rel.Assets {
		if match(a.Name) {
			return a.Name, a.URL, nil
		}
	}
	return "", "", fmt.Errorf("no download for this computer in %s", repo)
}

func download(url, dst string) error {
	return downloadContext(context.Background(), url, dst)
}

func downloadContext(ctx context.Context, url, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "SpareCycles")
	resp, err := httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download failed: %s", resp.Status)
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".tool-download-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(f.Name(), dst)
}

// extract unpacks .zip or .tar.gz into dir.
func extract(archive, dir string) error {
	_ = os.MkdirAll(dir, 0o755)
	if strings.HasSuffix(archive, ".zip") {
		z, err := zip.OpenReader(archive)
		if err != nil {
			return err
		}
		defer z.Close()
		for _, f := range z.File {
			p := filepath.Join(dir, f.Name)
			if !strings.HasPrefix(p, filepath.Clean(dir)+string(os.PathSeparator)) {
				continue
			}
			if f.FileInfo().IsDir() {
				_ = os.MkdirAll(p, 0o755)
				continue
			}
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			r, err := f.Open()
			if err != nil {
				return err
			}
			w, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode()|0o600)
			if err != nil {
				r.Close()
				return err
			}
			_, err = io.Copy(w, r)
			r.Close()
			w.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	fh, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer fh.Close()
	gz, err := gzip.NewReader(fh)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		p := filepath.Join(dir, h.Name)
		if !strings.HasPrefix(p, filepath.Clean(dir)+string(os.PathSeparator)) {
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			_ = os.MkdirAll(p, 0o755)
		case tar.TypeReg:
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			w, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode)|0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(w, tr)
			w.Close()
			if err != nil {
				return err
			}
		}
	}
}

// installBinary downloads a release archive and copies the first file whose base name matches want into tools/bin/<as>.
func installBinary(key, repo string, match func(string) bool, want *regexp.Regexp, as string) error {
	setInstall(key, "Finding the right download", nil, false)
	name, url, err := githubAsset(repo, match)
	if err != nil {
		return err
	}
	tmp := filepath.Join(toolsDir(), "dl", name)
	setInstall(key, "Downloading "+name, nil, false)
	if err := download(url, tmp); err != nil {
		return err
	}
	out := filepath.Join(toolsDir(), "dl", name+".d")
	_ = os.RemoveAll(out)
	setInstall(key, "Unpacking", nil, false)
	if err := extract(tmp, out); err != nil {
		return err
	}
	var found string
	_ = filepath.Walk(out, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && found == "" && want.MatchString(info.Name()) {
			found = p
		}
		return nil
	})
	if found == "" {
		return fmt.Errorf("download did not contain %s", as)
	}
	dst := filepath.Join(toolsDir(), "bin", exe(as))
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	_ = os.Remove(dst)
	if err := os.Rename(found, dst); err != nil {
		return err
	}
	_ = os.Chmod(dst, 0o755)
	_ = os.RemoveAll(out)
	_ = os.Remove(tmp)
	return nil
}

func archTriple() (arch, osTriple string) {
	arch = map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	osTriple = map[string]string{"linux": "unknown-linux-gnu", "windows": "pc-windows-msvc", "darwin": "apple-darwin"}[runtime.GOOS]
	return
}

// ---------- the build tools every project needs: python + ninja (via uv) ----------

var buildToolsMu sync.Mutex

func ensureBuildTools() error {
	buildToolsMu.Lock()
	defer buildToolsMu.Unlock()
	key := "buildtools"
	if fileExists(venvBin("python")) && fileExists(venvBin("ninja")) {
		setInstall(key, "Ready", nil, true)
		return nil
	}
	arch, tri := archTriple()
	if findTool("uv") == "" || !strings.HasPrefix(findTool("uv"), toolsDir()) {
		ext := ".tar.gz"
		if runtime.GOOS == "windows" {
			ext = ".zip"
		}
		want := "uv-" + arch + "-" + tri + ext
		if err := installBinary(key, "astral-sh/uv", func(n string) bool { return n == want },
			regexp.MustCompile(`^uv(\.exe)?$`), "uv"); err != nil {
			setInstall(key, "Could not get uv", err, false)
			return err
		}
	}
	uv := filepath.Join(toolsDir(), "bin", exe("uv"))
	env := append(os.Environ(), "UV_PYTHON_INSTALL_DIR="+filepath.Join(toolsDir(), "python"), "UV_CACHE_DIR="+filepath.Join(toolsDir(), "uv-cache"))
	run := func(step string, args ...string) error {
		setInstall(key, step, nil, false)
		c := newCmd(uv, args...)
		c.Env = env
		prepareCmdOS(c)
		out, err := c.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s: %v: %s", step, err, tail(string(out), 400))
		}
		return nil
	}
	if err := run("Getting Python", "venv", "--python", "3.12", "--managed-python", filepath.Join(toolsDir(), "venv")); err != nil {
		// older uv: no --managed-python flag
		if err2 := run("Getting Python", "venv", "--python", "3.12", filepath.Join(toolsDir(), "venv")); err2 != nil {
			setInstall(key, "Could not set up Python", err2, false)
			return err2
		}
	}
	if err := run("Getting ninja", "pip", "install", "--python", venvBin("python"), "ninja"); err != nil {
		setInstall(key, "Could not get ninja", err, false)
		return err
	}
	setInstall(key, "Ready", nil, true)
	return nil
}

func tail(s string, n int) string {
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}
