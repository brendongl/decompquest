package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type sevenZipMember struct {
	name string
	size int64
}

func installedSevenZip() string {
	for _, name := range []string{"7zz", "7z", "7za"} {
		if p := findTool(name); p != "" {
			return p
		}
	}
	if runtime.GOOS == "windows" {
		if base := os.Getenv("ProgramFiles"); filepath.IsAbs(base) {
			p := filepath.Join(base, "7-Zip", "7z.exe")
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				return p
			}
		}
	}
	return ""
}

// Strictly parse technical listing records. Names are used only as literal
// command arguments, never as output paths; unknown record fields fail closed.
func parseSevenZipListing(raw string, budget int64) ([]sevenZipMember, error) {
	bad := func() ([]sevenZipMember, error) {
		return nil, fmt.Errorf("7z listing is ambiguous, encrypted, split, or exceeds your storage limit; extract it yourself first")
	}
	if len(raw) > 1<<20 || !utf8.ValidString(raw) || budget <= 0 {
		return bad()
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	i := strings.Index(raw, "\n----------\n")
	if i < 0 {
		return bad()
	}
	header := raw[:i]
	if !strings.Contains(header, "\nType = 7z\n") || strings.Contains(header, "Volumes =") || strings.Contains(header, "Offset =") {
		return bad()
	}
	var members []sevenZipMember
	seen := map[string]bool{}
	remaining, count := budget, 0
	for _, block := range strings.Split(strings.TrimSpace(raw[i+12:]), "\n\n") {
		if strings.TrimSpace(block) == "" {
			continue
		}
		count++
		if count > 2000 {
			return bad()
		}
		fields := map[string]string{}
		for _, line := range strings.Split(block, "\n") {
			k, v, ok := strings.Cut(line, " = ")
			if !ok {
				return bad()
			}
			if _, duplicate := fields[k]; duplicate {
				return bad()
			}
			switch k {
			case "Path", "Size", "Packed Size", "Modified", "Created", "Accessed", "Attributes", "CRC", "Encrypted", "Method", "Block", "Folder":
			default:
				return bad()
			}
			fields[k] = v
		}
		name, attrs := fields["Path"], fields["Attributes"]
		if name == "" || len(name) > 4096 || strings.TrimSpace(name) != name || strings.ContainsAny(name, "\\:*?\"") || strings.Contains(name, " = ") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return bad()
		}
		for _, part := range strings.Split(name, "/") {
			if part == "" || part == "." || part == ".." {
				return bad()
			}
		}
		fold := strings.ToLower(name)
		if seen[fold] {
			return bad()
		}
		seen[fold] = true
		if fields["Encrypted"] != "-" {
			return bad()
		}
		size, err := strconv.ParseInt(fields["Size"], 10, 64)
		if err != nil || size < 0 || size > remaining {
			return bad()
		}
		remaining -= size // Includes ignored solid members' expanded bytes.
		if attrs == "" {
			return bad()
		}
		if strings.HasPrefix(attrs, "D") || fields["Folder"] == "+" {
			continue
		}
		// Unix permissions can identify links/devices; Windows regular records
		// have attributes such as A or A_ without a Unix mode suffix.
		parts := strings.Fields(attrs)
		if len(parts) > 1 && (len(parts[len(parts)-1]) != 10 || parts[len(parts)-1][0] != '-') {
			return bad()
		}
		if gameExtension(name) {
			members = append(members, sevenZipMember{name, size})
		}
	}
	if len(members) == 0 {
		return nil, fmt.Errorf("7z archive contains no supported game images; nested archives must be extracted first")
	}
	return members, nil
}

type sevenZipBoundedWriter struct {
	dst      io.Writer
	left     int64
	cancel   context.CancelFunc
	exceeded bool
}

func (w *sevenZipBoundedWriter) Write(b []byte) (int, error) {
	if int64(len(b)) > w.left {
		w.exceeded = true
		w.cancel()
		return 0, fmt.Errorf("7z output exceeds its limit")
	}
	n, err := w.dst.Write(b)
	w.left -= int64(n)
	return n, err
}

func runSevenZip(ctx context.Context, tool, dir string, dst io.Writer, limit int64, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	cmd := limitedCmd(ctx, dir, []string{"LC_ALL=C.UTF-8"}, tool, args...)
	out := &sevenZipBoundedWriter{dst: dst, left: limit, cancel: cancel}
	stderr := &sevenZipBoundedWriter{dst: io.Discard, left: 65536, cancel: cancel}
	cmd.Stdout, cmd.Stderr = out, stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	afterStart(cmd)
	trackPID(cmd.Process.Pid, true)
	err := cmd.Wait()
	afterWait(cmd)
	trackPID(cmd.Process.Pid, false)
	if out.exceeded || stderr.exceeded {
		return fmt.Errorf("7z output exceeded the declared size or safety limit")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("7-Zip could not read this archive; it may be damaged, password protected, split, or unsupported. Extract it yourself first")
	}
	return nil
}

func unpackSevenZip(ctx context.Context, path, root string, budget int64) ([]string, error) {
	tool := installedSevenZip()
	if tool == "" {
		return nil, fmt.Errorf("7z archives need 7-Zip installed on the computer running DecompQuest. Install 7-Zip or extract the archive yourself, then choose the game file. Nothing was changed")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	var magic [6]byte
	_, err = io.ReadFull(f, magic[:])
	f.Close()
	if err != nil || !bytes.Equal(magic[:], []byte{'7', 'z', 0xbc, 0xaf, 0x27, 0x1c}) {
		return nil, fmt.Errorf("this is not a complete 7z archive; extract split or self-extracting archives yourself first")
	}
	var listing bytes.Buffer
	if err := runSevenZip(ctx, tool, root, &listing, 1<<20, "l", "-slt", "-sccUTF-8", "-bd", "--", path); err != nil {
		return nil, err
	}
	members, err := parseSevenZipListing(listing.String(), budget)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, member := range members {
		out, err := os.CreateTemp(root, "game-*"+strings.ToLower(filepath.Ext(member.name)))
		if err != nil {
			return nil, err
		}
		err = runSevenZip(ctx, tool, root, out, member.size, "x", "-so", "-spd", "-sccUTF-8", "-bd", "-mmt=1", "--", path, member.name)
		st, statErr := out.Stat()
		closeErr := out.Close()
		if err != nil {
			return nil, err
		}
		if statErr != nil {
			return nil, statErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if st.Size() != member.size {
			return nil, fmt.Errorf("7z member size did not match its listing; no game was imported")
		}
		paths = append(paths, out.Name())
	}
	return paths, nil
}
