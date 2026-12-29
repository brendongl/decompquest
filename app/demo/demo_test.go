package demo

import (
	"go/parser"
	gotoken "go/token"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// run is a tiny DQ-1 for the tests; demo.js has the one people see.
func run(t *testing.T, code []byte, mem []int32, args ...int32) int32 {
	t.Helper()
	var r [registers]int32
	copy(r[:], args)
	for pc, steps := 0, 0; ; steps++ {
		if steps > 10000 || pc < 0 || pc+4 > len(code) {
			t.Fatalf("code ran away at %d", pc)
		}
		op, a, b, c := code[pc], code[pc+1], code[pc+2], code[pc+3]
		wide := int(int16(uint16(b)<<8 | uint16(c)))
		pc += 4
		switch {
		case op == opLI:
			r[a] = int32(wide)
		case op == opLD:
			r[a] = mem[wide]
		case op == opST:
			mem[wide] = r[a]
		case op == opMOV:
			r[a] = r[b]
		case op == opBZ && r[a] == 0, op == opBNZ && r[a] != 0, op == opJMP:
			pc += wide * 4
		case op == opBZ, op == opBNZ:
		case op == opRET:
			return r[0]
		case op >= opADD+immediate:
			r[a] = Arith(op-immediate, r[b], int32(int8(c)))
		default:
			r[a] = Arith(op, r[b], r[c])
		}
	}
}

func TestOriginalComesFromItsSource(t *testing.T) {
	src, err := os.ReadFile("original/game.c")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`(?ms)^(?:int|void) (\w+)\(.*?^}\n`).FindAllStringSubmatch(string(src), -1)
	if len(found) != len(originals) || len(found) != len(Load().Pieces) {
		t.Fatalf("source has %d pieces, original.hex %d, recording %d", len(found), len(originals), len(Load().Pieces))
	}
	for _, m := range found {
		if res := Check(m[1], m[0]); !res.OK {
			t.Errorf("%s: original.hex is out of date; run go run ./tools/demo build", m[1])
		}
	}
}

func TestRecordedAnswers(t *testing.T) {
	start := time.Now()
	misses := 0
	for _, p := range Load().Pieces {
		if p.Title == "" || p.Short == "" || p.Effect == "" || p.Original == "" || len(p.Tries) == 0 {
			t.Fatalf("%s is incomplete", p.ID)
		}
		for i, try := range p.Tries {
			res := Check(p.ID, try.Code)
			if last := i == len(p.Tries)-1; res.OK != last || (res.Percent == 100) != last {
				t.Errorf("%s try %d: ok=%v %d%%", p.ID, i+1, res.OK, res.Percent)
			}
			if !res.OK {
				misses++
			}
			if res.OK && (res.Bytes != p.Original || res.Wrong != 0) {
				t.Errorf("%s: a match must be the original bytes", p.ID)
			}
		}
	}
	if misses == 0 {
		t.Error("the demo needs at least one honest miss to explain the loop")
	}
	if spent := time.Since(start); spent > 5*time.Second {
		t.Errorf("compiling every try took %s; the whole demo must fit in a minute", spent)
	}
	if g := Load(); g.Model == "" || g.Recorded == "" {
		t.Error("the page must say who wrote the answers and when")
	}
}

// One changed byte anywhere must fail, and must never be rounded up to 100%.
func TestOneChangedByteFails(t *testing.T) {
	for id, original := range originals {
		if res := compare(original, append([]byte(nil), original...)); !res.OK || res.Percent != 100 {
			t.Fatalf("%s does not match itself", id)
		}
		for i := range original {
			changed := append([]byte(nil), original...)
			changed[i] ^= 1
			if res := compare(original, changed); res.OK || res.Percent > 99 || res.Wrong < 1 {
				t.Fatalf("%s: changed byte %d was not caught: %+v", id, i, res)
			}
		}
		for _, b := range [][]byte{nil, original[4:], original[:len(original)-4], append(append([]byte(nil), original...), 0x2F, 0, 0, 0)} {
			if res := compare(original, b); res.OK || res.Percent > 99 || res.Wrong != 4 && b != nil {
				t.Fatalf("%s: a missing or extra instruction was not caught: %+v", id, res)
			}
		}
	}
}

// Changing any single number in a matching piece must stop it from matching.
func TestChangedNumberFails(t *testing.T) {
	number := regexp.MustCompile(`\b\d+\b`)
	for _, p := range Load().Pieces {
		code := p.Tries[len(p.Tries)-1].Code
		for _, at := range number.FindAllStringIndex(code, -1) {
			changed := code[:at[0]] + "1" + code[at[0]:] // 58 becomes 158
			if res := Check(p.ID, changed); res.OK {
				t.Errorf("%s still matches after changing a number:\n%s", p.ID, changed)
			}
		}
	}
}

func TestCompilerGetsTheAnswersRight(t *testing.T) {
	for _, tc := range []struct {
		body string
		x, y int32
		want int32
	}{
		{"return 2 + 3 * 4 - 1;", 0, 0, 13},
		{"return x - y - 1;", 10, 3, 6},
		{"return (x + y) * (x - y);", 7, 3, 40},
		{"return x / y * 10 + x % y;", -7, 2, -31},
		{"return -x + ~y;", 5, 1, -7},
		{"return x << 3 | y >> 1 ^ 1;", 1, 6, 10},
		{"return x < y ? 1 : x == y ? 2 : 3;", 4, 4, 2},
		{"return x && !y || x == 9;", 9, 1, 1},
		{"return !(x < 3 && y > 3);", 2, 4, 0},
		{"int n = 0; while (x > 0) { n += x; x--; } return n;", 10, 0, 55},
		{"if (x < 0) x = -x; else if (x > 5) { x = 5; } return x;", 9, 0, 5},
		{"if (x) { if (y) return 1; } else return 2; return 3;", 1, 0, 3},
		{"score = x; score *= 3; streak = score + 1; return streak - score * 2;", 4, 0, -11},
		{"return 0x7FFF * 3 % 1000;", 0, 0, 301},
		{"return x / y;", 5, 0, 0},
	} {
		code, err := Compile("f", "int f(int x, int y) { "+tc.body+" }")
		if err != nil {
			t.Errorf("%s: %v", tc.body, err)
			continue
		}
		if got := run(t, code, make([]int32, len(Globals)), tc.x, tc.y); got != tc.want {
			t.Errorf("%s with %d, %d = %d, want %d\n%s", tc.body, tc.x, tc.y, got, tc.want, Listing(code))
		}
	}
}

// The code box accepts anything, so nothing typed there may crash or hang the app.
func TestBadCodeIsRefusedPolitely(t *testing.T) {
	for _, src := range []string{
		"", "int", "int f(", "int f(int x) {", "int f(int x) { return x }", "int f(int x) { return z; }",
		"int g(int x) { return x; }", "int f(int x) { return 99999; }", "int f(int x) { return 99999999999; }",
		"int f(int x) { if (x) return 1; }", "int f(int x) { int x = 1; return x; }", "int f(int x) { return x; } int",
		"/* never closed", "int f(int x) { return @; }", "int f(int x) { return " + strings.Repeat("(", 1500) + "x; }",
		"int f(int x) { return " + strings.Repeat("-", 3000) + "x; }", "int f(int x) " + strings.Repeat("{", 3000),
		"int f(int x) { return x; }" + strings.Repeat(" ", MaxSource),
		"int f(int a,int b,int c,int d,int e,int g,int h,int i,int j,int k,int l,int m,int n,int o,int p,int q,int r) { return a; }",
		"void f(void) { " + strings.Repeat("score++;", 400) + " }",
	} {
		if _, err := Compile("f", src); err == nil {
			t.Errorf("accepted %.60q", src)
		} else if len(err.Error()) > 300 && !strings.HasPrefix(err.Error(), "Line") {
			t.Errorf("odd message for %.60q: %v", src, err)
		}
	}
	rng := rand.New(rand.NewSource(1))
	bits := strings.Fields("int void f ( ) { } ; , x y score = += ++ - ! ~ ? : && || < << 0 1 58 0xF84 if else while return % /")
	for i := 0; i < 20000; i++ {
		var b strings.Builder
		b.WriteString("int f(int x, int y) { ")
		for n := rng.Intn(25); n > 0; n-- {
			b.WriteString(bits[rng.Intn(len(bits))] + " ")
		}
		_, _ = Compile("f", b.String()+"}")
	}
}

// The demo works with the network unplugged and leaves files and programs alone, because it has no
// way to reach any of them.
func TestDemoCannotReachAnything(t *testing.T) {
	allowed := map[string]bool{"bytes": true, "embed": true, "encoding/hex": true, "encoding/json": true,
		"fmt": true, "strconv": true, "strings": true, "time": true}
	files, _ := filepath.Glob("*.go")
	if len(files) < 4 {
		t.Fatalf("found only %v", files)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(gotoken.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if path := strings.Trim(imp.Path.Value, `"`); !allowed[path] {
				t.Errorf("%s imports %s; the demo must stay offline and leave the computer alone", name, path)
			}
		}
	}
}
