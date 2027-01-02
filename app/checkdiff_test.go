package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Made-up instructions in the form the disassembler prints.
const diffGame = `.fn setUsed, global
/* 80086724 00000D54  2C 04 00 00 */	cmpwi r4, 0x0
/* 80086734 00000D64  41 80 00 08 */	blt .L_8008673C
/* 80086738 00000D68  4E 80 00 20 */	blr
.L_8008673C:
/* 8008673C 00000D6C  7C 80 1E 70 */	srawi r0, r4, 3
/* 80086740 00000D70  C0 02 00 00 */	lfs f1, lbl_80330A28@sda21(r0)
/* 80086744 00000D74  38 60 00 00 */	li r3, table@sda21
/* 80086748 00000D78  54 80 07 7E */	clrlwi r0, r4, 29
/* 8008674C 00000D7C  4E 80 00 20 */	blr
.endfn setUsed

.obj lbl_80330A28, local
	.float 1
.endobj lbl_80330A28
`

// The same function from a new compile: other addresses, other label names, the compiler's own data name.
var diffSame = strings.NewReplacer(".L_8008673C", ".L_00000D28", "80086", "00000", "lbl_80330A28@sda21", `"@196"@sda21`).Replace(diffGame)

func TestListingDifference(t *testing.T) {
	if got := listingDifference(diffGame, diffSame); !strings.HasPrefix(got, "Every instruction matches") || !strings.Contains(got, `"@196"`) {
		t.Fatalf("only names differ, got:\n%s", got)
	}
	li, cl := "li r3, table@sda21", "clrlwi r0, r4, 29"
	swapped := strings.NewReplacer(li, cl, cl, li).Replace(diffSame)
	got := listingDifference(diffGame, swapped)
	for _, want := range []string{"The game has 8 instructions, your version has 8.", "-   14  li r3, table@sda21", "+   18  li r3, table@sda21"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "-    C") || strings.Contains(got, "blt .L_") {
		t.Fatalf("a matching line was marked, or a label was left in:\n%s", got)
	}
	// An extra instruction moves everything after it, but is one difference.
	extra := strings.Replace(diffSame, "\tsrawi", "\tmr r5, r4\n\tsrawi", 1)
	if got := listingDifference(diffGame, extra); strings.Count(got, "\n+") != 1 || strings.Count(got, "\n-") != 0 {
		t.Fatalf("one added instruction, got:\n%s", got)
	}
	// The same jump to another place is a difference.
	jump := strings.Replace(strings.Replace(diffSame, ".L_00000D28:\n", "", 1), "\tclrlwi", "\t@@\n\tclrlwi", 1)
	jump = strings.Replace(jump, "/* 00000748 00000D78  54 80 07 7E */	@@\n", ".L_00000D28:\n", 1)
	if got := listingDifference(diffGame, jump); !strings.Contains(got, "-    4  blt 0xC") || !strings.Contains(got, "+    4  blt 0x18") {
		t.Fatalf("a jump to another place, got:\n%s", got)
	}
	// Different data of the game is a difference even when neither has a real name.
	if got := listingDifference(diffGame, strings.ReplaceAll(diffGame, "lbl_80330A28@", "lbl_80330A2C@")); !strings.Contains(got, "+   10  lfs f1, lbl_80330A2C@sda21(r0)") {
		t.Fatalf("other data, got:\n%s", got)
	}
	if got := listingDifference(diffGame, ""); got != "" {
		t.Fatalf("nothing to compare, got:\n%s", got)
	}
}

func TestListingDifferenceStaysShort(t *testing.T) {
	var a, b strings.Builder
	for i := 0; i < 1500; i++ {
		a.WriteString("\tli r3, 0x1\n\tblr\n")
		b.WriteString("\tli r4, 0x1\n\tblr\n")
	}
	got := listingDifference(a.String(), b.String())
	if n := strings.Count(got, "\n"); n > diffMaxLines+5 {
		t.Fatalf("%d lines is too much for one answer", n)
	}
	if !strings.Contains(got, "more lines differ further down") {
		t.Fatalf("does not say that there is more:\n%s", got[len(got)-200:])
	}
	if got := listingDifference(strings.Repeat("\tli r3, 0x1\n", 5000), strings.Repeat("\tli r4, 0x1\n", 5000)); got != "" {
		t.Fatal("a huge function must be left out")
	}
}

func TestUnitObjectsStayInTheProject(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "objdiff.json"), []byte(`{"units":[
		{"name":"main/a","target_path":"build/X/obj/a.o","base_path":"build/X/src/a.o"},
		{"name":"main/b","target_path":"../../secret.o","base_path":"/etc/passwd"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	game, ours := unitObjects(dir, "main/a")
	if game != filepath.Join(dir, "build", "X", "obj", "a.o") || ours != filepath.Join(dir, "build", "X", "src", "a.o") {
		t.Fatal(game, ours)
	}
	if game, ours := unitObjects(dir, "main/b"); game != "" || ours != "" {
		t.Fatal("left the project:", game, ours)
	}
	if game, _ := unitObjects(dir, "main/c"); game != "" {
		t.Fatal("unknown unit:", game)
	}
}

func TestNoteAfterBuild(t *testing.T) {
	for note, want := range map[string]bool{
		noteUnchanged: false, noteNoBuild: false, "No progress report after rebuild": false,
		"Used a trick (inline assembly/pragma) instead of real code": false,
		noteSize: true, noteOverall: true, noteWorse + " (x)": true, noteGotTo + " 88%; the AI tried and handed it back": true,
	} {
		if noteAfterBuild(note) != want {
			t.Errorf("%q: want %v", note, want)
		}
	}
}
