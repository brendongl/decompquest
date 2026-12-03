package main

// Gex's recipe is deliberately project-specific. The checked-in compiler is an
// x86 Linux executable; these commands are not a claim of generic N64 support.
// The caller pins the upstream checkout, provides an isolated Python environment
// and MIPS binutils, and independently hashes rom.z64 on a full build.

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var gex64Requirements = []string{"splat64[mips]==0.41.0", "spimdisasm==1.41.0"}

func gex64BuildSteps(python string, jobs int, full bool) [][]string {
	if jobs < 1 {
		jobs = 1
	}
	// Invoke Python directly so an unrelated system python3 cannot silently use
	// a different splat installation. Full disassembly supplies independent
	// target objects for every source unit in the objdiff report.
	steps := [][]string{
		{python, "-B", "-m", "splat", "split", "gexenterthegecko.yaml", "--make-full-disasm-for-code"},
		{"make", "-j", strconv.Itoa(jobs), "buildobjdiff"},
		{python, "-B", "genobjdiff.py"},
		{"./tools/objdiff", "report", "generate", "-o", "build/report.json"},
	}
	if full {
		// A report split creates extra original-assembly objects for C units.
		// They are comparison targets, not link inputs. Clear those generated
		// files and link from an ordinary split first, then regenerate the
		// independent report. The pinned clean target never removes source or
		// the user's imported input. This also handles partial -> full checks.
		steps = append([][]string{
			{"make", "clean"},
			{python, "-B", "-m", "splat", "split", "gexenterthegecko.yaml"},
			{"make", "-j", strconv.Itoa(jobs), "build"},
		}, steps...)
	}
	return steps
}

// normalizeGex64Report restores the source mapping absent from the upstream
// report and prevents original-assembly placeholders from counting as C work.
func normalizeGex64Report(dir string, r *Report) error {
	b, err := readAdapterMetadata(filepath.Join(dir, "objdiff.json"))
	if err != nil {
		return err
	}
	var config struct {
		Units []struct {
			Name string `json:"name"`
			Base string `json:"base_path"`
		} `json:"units"`
	}
	if err := json.Unmarshal(b, &config); err != nil {
		return fmt.Errorf("read Gex source mapping: %w", err)
	}
	mapping := make(map[string]string, len(config.Units))
	for _, u := range config.Units {
		if u.Name == "" {
			return fmt.Errorf("Gex source mapping has an unnamed unit")
		}
		if _, exists := mapping[u.Name]; exists {
			return fmt.Errorf("Gex source mapping repeats unit %q", u.Name)
		}
		if u.Base == "" {
			mapping[u.Name] = "" // Original assembly has no compiled C source.
			continue
		}
		clean := path.Clean(u.Base)
		if !strings.HasPrefix(u.Base, "build/src/") || !strings.HasPrefix(clean, "build/src/") || !strings.HasSuffix(clean, ".o") ||
			strings.ContainsAny(u.Base, "\\:\x00") {
			return fmt.Errorf("Gex source mapping has an unsafe object path")
		}
		sourceBase := strings.TrimSuffix(strings.TrimPrefix(clean, "build/"), ".o")
		// Upstream's handwritten-assembly units use paths such as
		// build/src/../src/os/getcount.o. They are not C contributions.
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(sourceBase+".c"))); os.IsNotExist(err) {
			if st, err := os.Stat(filepath.Join(dir, filepath.FromSlash(sourceBase+".s"))); err == nil && st.Mode().IsRegular() {
				mapping[u.Name] = ""
				continue
			}
		}
		mapping[u.Name] = sourceBase + ".c"
	}
	return normalizeAdapterReport(dir, r, mapping)
}

var adapterAsmMacro = regexp.MustCompile(`\b(?:INCLUDE_ASM|INCLUDE_RODATA)\s*\(`)
var adapterNamedAsmMacro = regexp.MustCompile(`\b(?:INCLUDE_ASM|INCLUDE_RODATA)\s*\(\s*"[^"\r\n]*"\s*,\s*([A-Za-z_][A-Za-z0-9_]*)\s*\)`)

// normalizeAdapterReport is also usable by other pinned adapters whose source
// mapping is supplied by trusted build configuration. A source-less unit and an
// INCLUDE_ASM function always score zero, even when their object bytes match.
// Unrecognized macro syntax fails closed instead of silently crediting assembly.
func normalizeAdapterReport(dir string, r *Report, mapping map[string]string) error {
	if r == nil || len(r.Fns) == 0 {
		return fmt.Errorf("the project produced no independently checked functions")
	}
	if mapping == nil {
		mapping = make(map[string]string)
		for _, f := range r.Fns {
			if previous, exists := mapping[f.Unit]; exists && previous != f.Source {
				return fmt.Errorf("the report gives inconsistent source paths for unit %q", f.Unit)
			}
			mapping[f.Unit] = f.Source
		}
	}
	placeholders := map[string]map[string]bool{}
	for _, source := range mapping {
		if source == "" {
			continue
		}
		if _, exists := placeholders[source]; exists {
			continue
		}
		ext := path.Ext(source)
		if !strings.HasPrefix(source, "src/") || (ext != ".c" && ext != ".cp" && ext != ".cpp" && ext != ".cc") ||
			path.Clean(source) != source || strings.ContainsAny(source, "\\:\x00") {
			return fmt.Errorf("the project reported an unsafe C source path")
		}
		abs := filepath.Join(dir, filepath.FromSlash(source))
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return fmt.Errorf("read checked source %s: %w", source, err)
		}
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return fmt.Errorf("the checked C source leaves the project folder")
		}
		b, err := readAdapterMetadata(resolved)
		if err != nil {
			return err
		}
		b = adapterSourceText(b)
		matches := adapterNamedAsmMacro.FindAllSubmatch(b, -1)
		if len(matches) != len(adapterAsmMacro.FindAll(b, -1)) {
			return fmt.Errorf("cannot safely identify an assembly placeholder in %s", source)
		}
		names := map[string]bool{}
		for _, match := range matches {
			names[string(match[1])] = true
		}
		placeholders[source] = names
	}
	var total, matched int64
	for key, f := range r.Fns {
		source, exists := mapping[f.Unit]
		if !exists {
			return fmt.Errorf("no trusted source mapping for reported unit %q", f.Unit)
		}
		if f.Size <= 0 || math.IsNaN(f.Match) || math.IsInf(f.Match, 0) || f.Match < 0 || f.Match > 100 {
			return fmt.Errorf("invalid function size or match score in project report")
		}
		f.Source = source
		if source == "" || placeholders[source][f.Name] {
			f.Match = 0
		}
		r.Fns[key] = f
		total += int64(f.Size)
		if f.Match == 100 {
			matched += int64(f.Size)
		}
	}
	r.TotalCode, r.MatchedCode = total, matched
	r.MatchedCodePct = float64(matched) * 100 / float64(total)
	return nil
}

// C removes escaped newlines before recognizing comments and tokens. Apply that
// ordering here, then replace comments with whitespace without changing string
// literals. A comment or line continuation must not hide an assembly macro.
func adapterSourceText(b []byte) []byte {
	s := strings.ReplaceAll(string(b), "\\\r\n", "")
	s = strings.ReplaceAll(s, "\\\n", "")
	out := []byte(s)
	var quote byte
	for i := 0; i < len(out); i++ {
		if quote != 0 {
			if out[i] == '\\' {
				i++
			} else if out[i] == quote {
				quote = 0
			}
			continue
		}
		if out[i] == '"' || out[i] == '\'' {
			quote = out[i]
			continue
		}
		if i+1 >= len(out) || out[i] != '/' {
			continue
		}
		if out[i+1] == '/' {
			for i < len(out) && out[i] != '\n' {
				out[i] = ' '
				i++
			}
		} else if out[i+1] == '*' {
			out[i], out[i+1] = ' ', ' '
			i += 2
			for i < len(out) {
				if i+1 < len(out) && out[i] == '*' && out[i+1] == '/' {
					out[i], out[i+1] = ' ', ' '
					i++
					break
				}
				if out[i] != '\n' {
					out[i] = ' '
				}
				i++
			}
		}
	}
	return out
}

func readAdapterMetadata(name string) ([]byte, error) {
	st, err := os.Stat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > 4<<20 {
		return nil, fmt.Errorf("project metadata is not a regular file smaller than 4 MiB")
	}
	return os.ReadFile(name)
}
