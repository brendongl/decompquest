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
	env := []string{"PATH=" + strings.Join(dirs, sep) + sep + os.Getenv("PATH")}
	if runtime.GOOS == "windows" {
		// Projects' scripts are written on systems where text files are UTF-8; Windows Python assumes
		// the old local code page, which breaks on names like José.
		env = append(env, "PYTHONUTF8=1")
	}
	return env
}

// certEnv lets the project's own download script check secure connections on a brand-new Windows PC,
// where Windows only fetches a certificate authority the first time one of its own apps needs it.
func certEnv() []string {
	pem := filepath.Join(toolsDir(), "venv", "Lib", "site-packages", "certifi", "cacert.pem")
	if runtime.GOOS != "windows" || !fileExists(pem) {
		return nil
	}
	return []string{"SSL_CERT_FILE=" + pem}
}

func findTool(name string) string {
	for _, p := range []string{filepath.Join(toolsDir(), "bin", exe(name)), filepath.Join(toolsDir(), name, "bin", exe(name)), venvBin(name)} {
		if fileExists(p) {
			return p
		}
	}
	home, _ := os.UserHomeDir()
	if p := filepath.Join(home, ".local", "bin", exe(name)); fileExists(p) {
		return p
	}
	// On Windows only a real .exe will do: npm installs .cmd scripts, which cannot take our instructions
	// (many lines, quotes) without garbling them. The app then installs the official program itself.
	if p, err := exec.LookPath(exe(name)); err == nil {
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
	// Size of the download in progress; 0 when nothing is downloading or the size is unknown.
	GotBytes   int64 `json:"gotBytes,omitempty"`
	TotalBytes int64 `json:"totalBytes,omitempty"`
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
	setupProgress(key, step)
}

// downloadProgress returns a callback that shows "Downloading X (12 of 45 MB)" while a file arrives.
func downloadProgress(key, step string) func(got, total int64) {
	return func(got, total int64) {
		text := step + " (" + sizeText(got, total) + ")"
		instMu.Lock()
		inst[key] = &InstallState{Step: text, GotBytes: got, TotalBytes: total}
		instMu.Unlock()
		setupProgress(key, text)
	}
}

func sizeText(got, total int64) string {
	mb := func(n int64) string {
		if n < 10<<20 {
			return fmt.Sprintf("%.1f", float64(n)/(1<<20))
		}
		return fmt.Sprint(n >> 20)
	}
	if total <= 0 {
		return mb(got) + " MB"
	}
	return mb(got) + " of " + mb(total) + " MB"
}

// setupProgress puts the current step on the dashboard while a shift is still preparing.
func setupProgress(key, step string) {
	if key != "buildtools" && !strings.HasPrefix(key, "proj:") {
		return
	}
	stMu.Lock()
	defer stMu.Unlock()
	for id, l := range lives {
		if l.Mode == "setup" && (key == "buildtools" || key == "proj:"+id) {
			l.Reason = step
		}
	}
	headline()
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

// latestAsset finds a file whose name never changes between releases. It needs no GitHub API call, which
// matters on shared connections (schools, offices, some providers) that have used up GitHub's hourly limit.
func latestAsset(repo, name string) (string, string, error) {
	return name, "https://github.com/" + repo + "/releases/latest/download/" + name, nil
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
	return downloadReporting(ctx, url, dst, nil)
}

// progressReader reports how much has arrived, at most twice a second.
type progressReader struct {
	r          io.Reader
	got, total int64
	last       time.Time
	report     func(got, total int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.got += int64(n)
	if err != nil || time.Since(p.last) >= 500*time.Millisecond {
		p.last = time.Now()
		p.report(p.got, p.total)
	}
	return n, err
}

func downloadReporting(ctx context.Context, url, dst string, report func(got, total int64)) error {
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
	body := io.Reader(resp.Body)
	if report != nil {
		body = &progressReader{r: resp.Body, total: resp.ContentLength, report: report}
	}
	if _, err := io.Copy(f, body); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return renameRetry(f.Name(), dst)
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
	return installAsset(key, name, url, want, as)
}

// fetchArchive downloads and unpacks one release file, showing its size and progress.
func fetchArchive(key, name, url string) (string, error) {
	tmp := filepath.Join(toolsDir(), "dl", name)
	label := map[string]string{"claude": "Claude", "codex": "Codex", "opencode": "the API-key helper", "buildtools": "build tools"}[key]
	if label == "" {
		label = name
	}
	setInstall(key, "Downloading "+label, nil, false)
	if err := downloadReporting(context.Background(), url, tmp, downloadProgress(key, "Downloading "+label)); err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	out := filepath.Join(toolsDir(), "dl", name+".d")
	if err := removeTree(out); err != nil {
		return "", err
	}
	setInstall(key, "Unpacking "+label, nil, false)
	return out, extract(tmp, out)
}

func installAsset(key, name, url string, want *regexp.Regexp, as string) error {
	out, err := fetchArchive(key, name, url)
	if err != nil {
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
	if err := renameRetry(found, dst); err != nil {
		return err
	}
	_ = os.Chmod(dst, 0o755)
	_ = os.RemoveAll(out)
	return nil
}

func archTriple() (arch, osTriple string) {
	arch = map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	osTriple = map[string]string{"linux": "unknown-linux-gnu", "windows": "pc-windows-msvc", "darwin": "apple-darwin"}[runtime.GOOS]
	return
}

// ---------- the build tools every project needs: python + ninja (via uv) ----------

// --no-config disables file discovery, but uv still accepts environment overrides
// for the installation target, package indexes and other settings.
func buildUVEnv(env []string) []string {
	clean := make([]string, 0, len(env)+2)
	for _, entry := range env {
		if len(entry) >= 3 && strings.EqualFold(entry[:3], "UV_") {
			continue
		}
		clean = append(clean, entry)
	}
	return append(clean, "UV_PYTHON_INSTALL_DIR="+filepath.Join(toolsDir(), "python"), "UV_CACHE_DIR="+filepath.Join(toolsDir(), "uv-cache"))
}

var downloadUV = func() error {
	arch, tri := archTriple()
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	name, url, _ := latestAsset("astral-sh/uv", "uv-"+arch+"-"+tri+ext)
	return installAsset("buildtools", name, url, regexp.MustCompile(`^uv(\.exe)?$`), "uv")
}

// The installer can disappear independently of the Python environment it created.
func ensureUV() (string, error) {
	uv := filepath.Join(toolsDir(), "bin", exe("uv"))
	if !fileExists(uv) {
		if err := downloadUV(); err != nil {
			setInstall("buildtools", "Could not get uv", err, false)
			return "", err
		}
	}
	return uv, nil
}

func ensureBuildTools() error {
	key := "buildtools"
	if fileExists(venvBin("python")) && fileExists(venvBin("ninja")) && (runtime.GOOS != "windows" || certEnv() != nil) {
		setInstall(key, "Ready", nil, true)
		return nil
	}
	uv, err := ensureUV()
	if err != nil {
		return err
	}
	env := buildUVEnv(os.Environ())
	run := func(step string, args ...string) error {
		setInstall(key, step, nil, false)
		c := newCmd(uv, append([]string{"--no-config"}, args...)...)
		c.Dir = toolsDir()
		c.Env = env
		prepareCmdOS(c)
		out, err := c.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s: %v: %s", step, err, tail(string(out), 400))
		}
		return nil
	}
	// A half-finished earlier attempt would make every retry fail the same way: start this folder clean.
	if err := removeTree(filepath.Join(toolsDir(), "venv")); err != nil {
		setInstall(key, "Could not set up Python", err, false)
		return err
	}
	if err := run("Getting Python (about 25 MB)", "venv", "--python", "3.12", "--managed-python", filepath.Join(toolsDir(), "venv")); err != nil {
		// older uv: no --managed-python flag
		if err2 := run("Getting Python", "venv", "--python", "3.12", filepath.Join(toolsDir(), "venv")); err2 != nil {
			setInstall(key, "Could not set up Python", err2, false)
			return err2
		}
	}
	if err := run("Getting the build runner (about 1 MB)", "pip", "install", "--python", venvBin("python"), "ninja", "certifi"); err != nil {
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

// watchFirstBuild says what is going on while a project's own scripts fetch its original compilers, which
// happens inside the first build and can take minutes. Call the returned function when the build ends.
func watchFirstBuild(key, dir string) func() {
	folders := []string{filepath.Join(dir, "build", "compilers"), filepath.Join(dir, "build", "binutils"), filepath.Join(dir, "build", "tools")}
	if ents, _ := os.ReadDir(folders[0]); len(ents) > 0 {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		for {
			var n int64
			for _, f := range folders {
				n += dirSizeBytes(f)
			}
			if ents, _ := os.ReadDir(folders[0]); len(ents) > 0 {
				setupProgress(key, "Build tools ready ("+sizeText(n, 0)+"). Building the game's code for the first time")
			} else {
				setupProgress(key, "Getting this game's build tools, one time only ("+sizeText(n, 0)+" of about 150 MB)")
			}
			select {
			case <-done:
				return
			case <-time.After(2 * time.Second):
			}
		}
	}()
	return func() { close(done) }
}
