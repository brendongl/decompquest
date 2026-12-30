package projcheck

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// The file list alone answers most questions about a build, because GitHub gives each file's content hash.

//go:embed buildcheck/known.json
var knownJSON []byte

//go:embed buildcheck/buildcheck.py
var BuildCheck []byte // the check of configure.py; only the listing job runs it

// KnownScripts returns the template data the build check needs beside it.
func KnownScripts() []byte { return knownJSON }

var known = func() (k struct {
	Files map[string][]string `json:"files"`
}) {
	if err := json.Unmarshal(knownJSON, &k); err != nil {
		panic(err)
	}
	return k
}()

// Look is what a file list says. Every text is written for the project's team.
type Look struct {
	GameFiles []string // files that look like the game itself: refused
	Strange   []string // things no build should need: a person has to look
	Changed   []string // build scripts that differ from every published template version
	Scripts   string   // hash over every file that could run or steer a build, except configure.py and config/
}

var (
	discImage = regexp.MustCompile(`(?i)\.(iso|gcm|rvz|wbfs|ciso|gcz|wia|nkit|xiso|z64|n64|v64|gba|nds|3ds|cia|xci|nsp|wad|xex|pkg|cue|chd|cso|pbp)$`)
	program   = regexp.MustCompile(`(?i)\.(dol|rel|rso|elf|xbe|bin|dat|arc|szs|exe|dll|self)$`)
	keepFile  = regexp.MustCompile(`(?i)(^|/)(\.gitkeep|\.gitignore|\.gitattributes|\.keep|readme[^/]*|[^/]*\.(md|txt|sha1|yml))$`)
	// Text the compiler, assembler or a reader uses. Everything else may be a tool and is part of Look.Scripts.
	sourceFile = regexp.MustCompile(`(?i)(\.(c|cp|cpp|cc|cxx|h|hh|hpp|hxx|inc|inl|s|asm|md|txt|rst|png|jpg|jpeg|gif|svg|ico|pdf|webp)|(^|/)(license|licence|copying|\.gitkeep|\.gitignore|\.clang-format|\.clang-tidy|\.editorconfig|\.mailmap|codeowners))$`)
	importable = regexp.MustCompile(`(?i)\.(py|pyc|pyo|pyd|pyw|so|pth|dll|dylib|zip|egg)$`)
	safePath   = regexp.MustCompile(`^[A-Za-z0-9_.+@#=,()\[\]{}!&'~$%^; -]+(/[A-Za-z0-9_.+@#=,()\[\]{}!&'~$%^; -]+)*$`)
)

// Python looks in the script's own folder before its own library, so a file named json.py beside configure.py would
// run instead of the real one. Names of every module the template loads, or that those load.
var pythonNames = func() map[string]bool {
	m := map[string]bool{"certifi": true, "sitecustomize": true, "usercustomize": true, "colorama": true}
	for _, n := range strings.Fields(`abc argparse array ast asyncio atexit base64 binascii bisect builtins bz2 calendar cmd codecs
 collections colorsys compression concurrent configparser contextlib contextvars copy copyreg csv ctypes curses dataclasses datetime
 decimal difflib dis email encodings ensurepip enum errno faulthandler fcntl filecmp fileinput fnmatch fractions ftplib functools gc
 genericpath getopt getpass gettext glob graphlib grp gzip hashlib heapq hmac html http idlelib imaplib importlib inspect io ipaddress
 itertools json keyword linecache locale logging lzma mailbox marshal math mimetypes mmap modulefinder msvcrt multiprocessing netrc nt
 ntpath nturl2path numbers opcode operator optparse os pathlib pdb pickle pickletools pkgutil platform plistlib poplib posix posixpath
 pprint profile pstats pty pwd py_compile pyclbr pydoc pyexpat queue quopri random re readline reprlib resource rlcompleter runpy sched
 secrets select selectors shelve shlex shutil signal site smtplib socket socketserver sqlite3 sre_compile sre_constants sre_parse ssl stat
 statistics string stringprep struct subprocess symtable sys sysconfig syslog tabnanny tarfile tempfile termios textwrap this threading
 time timeit tkinter token tokenize tomllib trace traceback tracemalloc tty turtle types typing unicodedata unittest urllib uuid venv
 warnings wave weakref webbrowser winreg winsound wsgiref xml xmlrpc zipapp zipfile zipimport zlib zoneinfo org nt java`) {
		m[n] = true
	}
	return m
}()

func show(p string) string {
	p = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return '?'
		}
		return r
	}, p)
	if len(p) > 80 {
		p = strings.ToValidUTF8(p[:80], "") + "…"
	}
	return p
}

// Check reads a file list. It never opens a file.
func (t Tree) Check() Look {
	var l Look
	strange := func(format string, a ...any) { l.Strange = append(l.Strange, fmt.Sprintf(format, a...)) }
	if t.Truncated {
		strange("The repository has too many files to list.")
	}
	seen := map[string]string{}
	var scripts []string
	for _, f := range t.Files {
		low := strings.ToLower(f.Path)
		top, rest, _ := strings.Cut(low, "/")
		switch {
		case f.Type == "tree":
			// folders are checked through their files
		case f.Type != "blob" || f.Mode == "160000":
			strange("%s is a link to another repository.", show(f.Path))
		case f.Mode == "120000":
			strange("%s is a link to another file.", show(f.Path))
		}
		if !safePath.MatchString(f.Path) && !sourceFile.MatchString(low) || strings.Contains("/"+f.Path+"/", "/../") ||
			strings.HasSuffix(f.Path, ".") || strings.HasSuffix(f.Path, " ") {
			strange("%s has an unusual name.", show(f.Path))
		}
		if other, twice := seen[low]; twice { // Windows would keep only one of them
			strange("%s and %s differ only in capital letters.", show(other), show(f.Path))
		}
		seen[low] = f.Path
		if f.Type != "blob" {
			continue
		}
		base := path.Base(low)
		stem, _, _ := strings.Cut(base, ".")
		inOrig := top == "orig" && rest != ""
		switch {
		case inOrig && f.Size > 0 && !keepFile.MatchString(low), discImage.MatchString(low),
			base == "main.dol" && f.Size > 0, f.Size > 25<<20:
			l.GameFiles = append(l.GameFiles, show(f.Path))
		case program.MatchString(low) && f.Size > 64<<10:
			strange("%s could be a program or game data.", show(f.Path))
		}
		if top == "build" && rest != "" || low == "build.ninja" || strings.HasPrefix(low, ".ninja") || low == "objdiff.json" {
			strange("%s belongs to a finished build and should not be in the repository.", show(f.Path))
		}
		here := path.Dir(low)
		if (here == "." || here == "tools") && importable.MatchString(low) && pythonNames[stem] ||
			(importable.MatchString(low) && strings.Count(low, "/") >= 1 && pythonNames[top]) ||
			(importable.MatchString(low) && top == "tools" && strings.Contains(rest, "/") && pythonNames[strings.SplitN(rest, "/", 2)[0]]) ||
			strings.Contains(low, "__pycache__") || strings.HasSuffix(low, ".pyc") {
			strange("%s could replace a part of Python itself.", show(f.Path))
		}
		if low == "tools.py" || strings.HasPrefix(low, "tools.") && importable.MatchString(low) {
			strange("%s could replace the build tools.", show(f.Path))
		}
		if here == "tools" && (stem == "ninja_syntax" || stem == "project") && importable.MatchString(low) && !strings.HasSuffix(low, ".py") {
			strange("%s could replace the build tools.", show(f.Path))
		}
		// The app installs packages from this file. A template alone cannot approve
		// them, even on a case-insensitive filesystem. The scripts hash covers the blob.
		if blobs, ok := known.Files[f.Path]; low == "pyproject.toml" || ok && !has(blobs, f.SHA) {
			l.Changed = append(l.Changed, f.Path)
		}
		if isScript(f.Path) {
			scripts = append(scripts, f.Path+"\x00"+f.Mode+"\x00"+f.SHA)
		}
	}
	for _, need := range []string{"tools/project.py", "tools/ninja_syntax.py", "tools/download_tool.py", "tools/transform_dep.py", "tools/decompctx.py"} {
		if seen[need] != need {
			l.Changed = append(l.Changed, need)
		}
	}
	scripts = append(scripts, l.Strange...) // an approval covers the oddities that were there, not new ones
	sort.Strings(scripts)
	h := sha256.Sum256([]byte(strings.Join(scripts, "\n")))
	l.Scripts = hex.EncodeToString(h[:])
	return l
}

func has(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func (t Tree) find(p string) (TreeFile, bool) {
	for _, f := range t.Files {
		if f.Path == p && f.Type == "blob" && f.Mode != "120000" {
			return f, true
		}
	}
	return TreeFile{}, false
}

var (
	outsidePath = regexp.MustCompile(`(^|[\s"':/\\\[,])\.\.($|[\s"'/\\\],])|(^|[\s"'\[,:])[/\\~]|\b[A-Za-z]:[/\\]|\\`)
	yamlTag     = regexp.MustCompile(`(?m)(^|\s)[!&*][A-Za-z!]`)
)

// ConfigLeavesProject says whether a decomp-toolkit settings file names a place outside the project. The toolkit
// writes files where these settings tell it to.
func ConfigLeavesProject(name, text string) bool {
	if strings.HasSuffix(name, "splits.txt") {
		for _, line := range strings.Split(text, "\n") {
			// "game/file.c:" starts a file; the indented lines under it are addresses.
			if line != "" && line[0] != '\t' && line[0] != ' ' && outsidePath.MatchString(strings.TrimRight(line, "\r")) {
				return true
			}
		}
		return false
	}
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			kept = append(kept, line)
		}
	}
	text = strings.Join(kept, "\n")
	return outsidePath.MatchString(text) || yamlTag.MatchString(text)
}

// Script is one file covered by the scripts hash.
type Script struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

// ScriptFiles lists every file a review is about: what ScriptsHash covers, and configure.py.
func (t Tree) ScriptFiles() (list []Script) {
	for _, f := range t.Files {
		if f.Type == "blob" && (f.Path == "configure.py" || isScript(f.Path)) {
			list = append(list, Script{f.Path, f.Mode, f.SHA, f.Size})
		}
	}
	return list
}

func isScript(p string) bool {
	low := strings.ToLower(p)
	top, _, _ := strings.Cut(low, "/")
	return p != "configure.py" && top != "config" && top != ".github" && p != "decompquest.json" && !sourceFile.MatchString(low)
}
