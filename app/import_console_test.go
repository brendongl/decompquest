package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sparecycles/sparecycles/internal/recipes"
)

func consoleTestRecipe(console string, payload []byte) recipes.Recipe {
	input := "original.z64"
	if console == "PS2" {
		input = "orig/" + ps2TestSerial + "/" + ps2TestSerial
	}
	return recipes.Recipe{Console: console, Input: input, InputSHA1: fmt.Sprintf("%x", sha1.Sum(payload)), Region: "synthetic test region", Version: "synthetic revision"}
}

func consoleTestWrite(t *testing.T, root, name string, payload []byte) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func consoleTestAssertFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("file %q changed or missing: %q, %v", filepath.Base(path), got, err)
	}
}

func consoleTestSeed(t *testing.T, p Project, r recipes.Recipe, payload []byte) string {
	t.Helper()
	dest := filepath.Join(gameDir(p.ID), filepath.FromSlash(r.Input))
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	consoleTestWrite(t, filepath.Dir(dest), filepath.Base(dest), payload)
	return dest
}

func consoleTestSwapped(b []byte, order int) []byte {
	b = bytes.Clone(b)
	for i := 0; i < len(b); i += order {
		for j := 0; j < order/2; j++ {
			b[i+j], b[i+order-1-j] = b[i+order-1-j], b[i+j]
		}
	}
	return b
}

func TestConsoleImportN64ByteOrdersAndExactHash(t *testing.T) {
	canonical := append([]byte{0x80, 0x37, 0x12, 0x40}, []byte("syntheticROM")...)
	for _, order := range []int{1, 2, 4} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			isolateShift(t)
			p, r := Project{ID: "n64-fixture", Game: "Synthetic N64 game"}, consoleTestRecipe("N64", canonical)
			original := consoleTestSwapped(canonical, order)
			input := consoleTestWrite(t, t.TempDir(), "input.n64", original)
			gc := importConsoleInput(context.Background(), p, r, input, GameCheck{})
			if !gc.OK {
				t.Fatal(gc)
			}
			consoleTestAssertFile(t, input, original)
			consoleTestAssertFile(t, filepath.Join(gameDir(p.ID), r.Input), canonical)
			wrong := bytes.Clone(original)
			wrong[len(wrong)-1] ^= 0x01
			consoleTestWrite(t, filepath.Dir(input), filepath.Base(input), wrong)
			gc = importConsoleInput(context.Background(), p, r, input, GameCheck{})
			if gc.OK || gc.Title != "Wrong game version" || !strings.Contains(gc.Message, r.InputSHA1) || !strings.Contains(gc.Message, r.Version) {
				t.Fatal(gc)
			}
			consoleTestAssertFile(t, filepath.Join(gameDir(p.ID), r.Input), canonical)
			consoleTestAssertFile(t, input, wrong)
		})
	}
}

func TestConsoleImportRejectsHeadersAndTruncationWithoutReplacing(t *testing.T) {
	canonical := append([]byte{0x80, 0x37, 0x12, 0x40}, []byte("syntheticROM")...)
	for _, tc := range []struct {
		name, console string
		data          []byte
	}{
		{"N64 wrong header", "N64", []byte("not a cartridge")},
		{"N64 incomplete header", "N64", []byte{0x80, 0x37, 0x12}},
		{"N64 canonical truncated", "N64", canonical[:len(canonical)-1]},
		{"N64 pair truncated", "N64", consoleTestSwapped(canonical, 2)[:len(canonical)-1]},
		{"N64 word truncated", "N64", consoleTestSwapped(canonical, 4)[:len(canonical)-1]},
		{"PS2 wrong header", "PS2", []byte("not an ELF executable")},
		{"PS2 incomplete header", "PS2", []byte{0x7f, 'E', 'L'}},
		{"unsupported console", "Xbox", []byte("unsupported")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateShift(t)
			p, r := Project{ID: "fixture"}, consoleTestRecipe(tc.console, canonical)
			dest := consoleTestSeed(t, p, r, []byte("previous verified copy"))
			input := consoleTestWrite(t, t.TempDir(), "input.bin", tc.data)
			if gc := importConsoleInput(context.Background(), p, r, input, GameCheck{}); gc.OK {
				t.Fatal("accepted bad input", gc)
			}
			consoleTestAssertFile(t, dest, []byte("previous verified copy"))
			consoleTestAssertFile(t, input, tc.data)
			if files, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), ".console-import-*")); len(files) != 0 {
				t.Fatal("temporary imports not cleaned", files)
			}
		})
	}
}

func TestConsoleImportPS2RawAndISOPreserveOriginal(t *testing.T) {
	payload := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("synthetic executable")...)
	for _, format := range []string{"raw", "iso"} {
		t.Run(format, func(t *testing.T) {
			isolateShift(t)
			p, r := Project{ID: "ps2-fixture", Game: "Synthetic PS2 game"}, consoleTestRecipe("PS2", payload)
			original, name := payload, ps2TestSerial
			if format == "iso" {
				original = ps2TestISO(ps2TestSerial + ";1")
				ps2TestBoth32(original[ps2TestEntry+10:], uint32(len(payload)))
				copy(original[24*ps2ISOSectorSize:], payload)
				name = "disc.ISO"
			}
			input := consoleTestWrite(t, t.TempDir(), name, original)
			if gc := importConsoleInput(context.Background(), p, r, input, GameCheck{}); !gc.OK {
				t.Fatal(gc)
			}
			dest := filepath.Join(gameDir(p.ID), filepath.FromSlash(r.Input))
			consoleTestAssertFile(t, dest, payload)
			consoleTestAssertFile(t, input, original)
			wrong := r
			wrong.InputSHA1 = strings.Repeat("0", 40)
			gc := importConsoleInput(context.Background(), p, wrong, input, GameCheck{})
			if gc.OK || gc.Title != "Wrong game version" || !strings.Contains(gc.Message, "previously verified copy are unchanged") {
				t.Fatal(gc)
			}
			consoleTestAssertFile(t, dest, payload)
			consoleTestAssertFile(t, input, original)
		})
	}
}

func TestConsoleImportPS2DiskBudget(t *testing.T) {
	payload := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("synthetic executable")...)
	for _, remaining := range []int64{0, int64(len(payload) - 1), int64(len(payload))} {
		t.Run(fmt.Sprint(remaining), func(t *testing.T) {
			isolateShift(t)
			p, r := Project{ID: "budget-fixture"}, consoleTestRecipe("PS2", payload)
			dest := consoleTestSeed(t, p, r, []byte("old"))
			cfg.DiskGB = 1
			f, err := os.Create(filepath.Join(cfg.WorkDir, "sparse-budget-fixture"))
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Truncate((1 << 30) - 3 - remaining); err != nil {
				f.Close()
				t.Fatal(err)
			}
			f.Close()
			if got := importBudget(filepath.Dir(dest)); got != remaining {
				t.Fatalf("fixture budget=%d, want%d", got, remaining)
			}
			input := consoleTestWrite(t, t.TempDir(), ps2TestSerial, payload)
			gc := importConsoleInput(context.Background(), p, r, input, GameCheck{})
			if gc.OK != (remaining == int64(len(payload))) {
				t.Fatalf("remaining%d: %+v", remaining, gc)
			}
			want := []byte("old")
			if gc.OK {
				want = payload
			}
			consoleTestAssertFile(t, dest, want)
			consoleTestAssertFile(t, input, payload)
		})
	}
}

func TestConsoleImportCancelledWhileWaitingForCopyPreservesExisting(t *testing.T) {
	isolateShift(t)
	payload := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("synthetic executable")...)
	p, r := Project{ID: "cancel-fixture"}, consoleTestRecipe("PS2", payload)
	dest := consoleTestSeed(t, p, r, []byte("old"))
	input := consoleTestWrite(t, t.TempDir(), ps2TestSerial, payload)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	importCopySlot <- struct{}{}
	defer func() { <-importCopySlot }()
	done := make(chan GameCheck, 1)
	go func() { done <- importConsoleInput(ctx, p, r, input, GameCheck{}) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		files, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), ".console-import-*"))
		if len(files) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("import never reached copy stage")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case gc := <-done:
		if gc.OK || !strings.Contains(gc.Message, "cancelled") {
			t.Fatal(gc)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("import ignored cancellation")
	}
	consoleTestAssertFile(t, dest, []byte("old"))
	consoleTestAssertFile(t, input, payload)
}

func TestConsoleImportCandidateNamesInLibraryUploadAndArchives(t *testing.T) {
	isolateShift(t)
	root := t.TempDir()
	payload := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("synthetic executable")...)
	for _, name := range []string{ps2TestSerial, strings.ToLower(ps2TestSerial), "rom.z64", "rom.v64", "rom.n64", "game.ELF"} {
		if !gameExtension(name) {
			t.Fatal("not recognized", name)
		}
		consoleTestWrite(t, root, name, payload)
	}
	count, want := 0, 6
	if runtime.GOOS == "windows" {
		want = 5 // the upper- and lower-case serial are one file there
	}
	if err := walkLibrary(context.Background(), root, func(string) error { count++; return nil }); err != nil || count != want {
		t.Fatalf("library candidates%d,%v", count, err)
	}
	for name, want := range map[string]string{ps2TestSerial: ".elf", ps2TestSerial + ".gz": ".elf.gz", "game.N64": ".n64", "game.ISO": ".iso"} {
		if got := importSuffix(name); got != want {
			t.Fatalf("upload staging suffix %q=%q want%q", name, got, want)
		}
	}
	for _, format := range []string{"zip", "gz"} {
		t.Run(format, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ps2TestSerial+"."+format)
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			if format == "zip" {
				w := zip.NewWriter(f)
				member, err := w.Create("folder/" + ps2TestSerial)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = member.Write(payload); err != nil {
					t.Fatal(err)
				}
				if err = w.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				w := gzip.NewWriter(f)
				if _, err = w.Write(payload); err != nil {
					t.Fatal(err)
				}
				if err = w.Close(); err != nil {
					t.Fatal(err)
				}
			}
			f.Close()
			extracted := t.TempDir()
			paths, err := unpackGameArchive(context.Background(), path, extracted, 1024)
			if err != nil || len(paths) != 1 {
				t.Fatalf("archive candidate%v %v", paths, err)
			}
			p, r := Project{ID: "archive-fixture"}, consoleTestRecipe("PS2", payload)
			if gc := importConsoleInput(context.Background(), p, r, paths[0], GameCheck{}); !gc.OK {
				t.Fatal(gc)
			}
			consoleTestAssertFile(t, filepath.Join(gameDir(p.ID), filepath.FromSlash(r.Input)), payload)
		})
	}
}

func TestN64SwapReaderTinyReadsAndPartialWords(t *testing.T) {
	for _, order := range []int{2, 4} {
		canonical := []byte{0, 1, 2, 3, 4, 5, 6, 7}
		r := &n64SwapReader{r: bytes.NewReader(consoleTestSwapped(canonical, order)), swap: order}
		var got []byte
		var one [1]byte
		for {
			n, err := r.Read(one[:])
			got = append(got, one[:n]...)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(got, canonical) {
			t.Fatal(got)
		}
		for _, n := range []int{1, 2, 3, 5, 6, 7} {
			r := &n64SwapReader{r: bytes.NewReader(make([]byte, n)), swap: order}
			if _, err := io.ReadAll(r); err != io.ErrUnexpectedEOF {
				t.Fatalf("order%d length%d accepted: %v", order, n, err)
			}
		}
	}
}

func TestConsoleImportExplainsFormatFailuresAndCancellation(t *testing.T) {
	isolateShift(t)
	for _, tc := range []struct {
		console, name, want string
		input               []byte
	}{
		{"N64", "invalid.n64", "N64 cartridge", []byte("not a cartridge")},
		{"PS2", "invalid.elf", "PS2 game executable", []byte("not an executable")},
		{"PS2", "incomplete.iso", "complete", []byte("short disc")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := consoleTestWrite(t, t.TempDir(), tc.name, tc.input)
			gc := importConsoleInput(context.Background(), Project{ID: "reason-fixture"}, consoleTestRecipe(tc.console, tc.input), input, GameCheck{})
			if gc.OK || !strings.Contains(gc.Message, tc.want) {
				t.Fatalf("format reason hidden: %+v", gc)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	input := consoleTestWrite(t, t.TempDir(), "cancelled.elf", []byte("\x7fELFfixture"))
	gc := importConsoleInput(ctx, Project{ID: "cancel-before-read"}, consoleTestRecipe("PS2", nil), input, GameCheck{})
	if gc.OK || !strings.Contains(gc.Message, "cancelled") {
		t.Fatalf("cancellation reason hidden: %+v", gc)
	}
}

func TestConsoleImportFailureWrappedErrorsAndPrivacy(t *testing.T) {
	for _, err := range []error{fmt.Errorf("wrapped: %w", context.Canceled), fmt.Errorf("wrapped: %w", context.DeadlineExceeded)} {
		gc := consoleImportFailure(GameCheck{OK: true}, err)
		if gc.OK || !strings.Contains(gc.Message, "cancelled") {
			t.Fatal(gc)
		}
	}
	gc := consoleImportFailure(GameCheck{}, &os.PathError{Op: "open", Path: "/private/example/original.iso", Err: os.ErrPermission})
	if strings.Contains(gc.Message, "/private/") || !strings.Contains(gc.Message, "permission") {
		t.Fatal(gc)
	}
	gc = consoleImportFailure(GameCheck{}, fmt.Errorf("wrapped: %w", io.ErrUnexpectedEOF))
	if !strings.Contains(gc.Message, "incomplete") {
		t.Fatal(gc)
	}
}

func TestConsoleImportPS2ISOBudgetCountsOnlyExecutable(t *testing.T) {
	payload := []byte("\x7fELFsynthetic executable")
	for _, remaining := range []int64{int64(len(payload) - 1), int64(len(payload))} {
		t.Run(fmt.Sprint(remaining), func(t *testing.T) {
			isolateShift(t)
			p, r := Project{ID: "iso-budget-fixture"}, consoleTestRecipe("PS2", payload)
			dest := consoleTestSeed(t, p, r, []byte("old"))
			cfg.DiskGB = 1
			f, err := os.Create(filepath.Join(cfg.WorkDir, "sparse-budget-fixture"))
			if err != nil {
				t.Fatal(err)
			}
			if err = f.Truncate((1 << 30) - 3 - remaining); err != nil {
				f.Close()
				t.Fatal(err)
			}
			f.Close()
			iso := ps2TestISO(ps2TestSerial + ";1")
			ps2TestBoth32(iso[ps2TestEntry+10:], uint32(len(payload)))
			copy(iso[24*ps2ISOSectorSize:], payload)
			input := consoleTestWrite(t, t.TempDir(), "original.iso", iso)
			gc := importConsoleInput(context.Background(), p, r, input, GameCheck{})
			if gc.OK != (remaining == int64(len(payload))) {
				t.Fatalf("remaining%d %+v", remaining, gc)
			}
			want := []byte("old")
			if gc.OK {
				want = payload
			}
			consoleTestAssertFile(t, dest, want)
			consoleTestAssertFile(t, input, iso)
		})
	}
}
