package demo

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strings"
)

// Row is one instruction of the original next to one instruction of the rebuilt piece.
// Either side is empty where the other has something extra.
type Row struct {
	Original string `json:"o"`
	Rebuilt  string `json:"r"`
}

// Result of checking one piece. OK is true only when every byte is the same.
type Result struct {
	OK      bool   `json:"ok"`
	Percent int    `json:"percent"` // 100 only when OK
	Wrong   int    `json:"wrong"`   // bytes that differ, are missing or are extra
	Total   int    `json:"total"`   // bytes in the original
	Rows    []Row  `json:"rows"`
	Bytes   string `json:"bytes"`           // the rebuilt piece, for the game on the page to run
	Error   string `json:"error,omitempty"` // why the code did not compile
	Micros  int64  `json:"micros"`          // time spent compiling and comparing
}

// compare lines both sides up instruction by instruction, so one extra instruction does not make
// everything after it look wrong, then counts bytes. The verdict itself is a plain byte comparison.
func compare(original, rebuilt []byte) Result {
	res := Result{OK: bytes.Equal(original, rebuilt), Total: len(original), Bytes: hex.EncodeToString(rebuilt)}
	n, m := len(original)/4, len(rebuilt)/4
	at := func(b []byte, i int) []byte { return b[i*4 : i*4+4] }
	diff := func(i, j int) int {
		d := 0
		for k := 0; k < 4; k++ {
			if original[i*4+k] != rebuilt[j*4+k] {
				d++
			}
		}
		return d
	}
	// cost[i][j]: fewest wrong bytes when lining up original[i:] with rebuilt[j:]
	cost := make([][]int, n+1)
	for i := n; i >= 0; i-- {
		cost[i] = make([]int, m+1)
		for j := m; j >= 0; j-- {
			switch {
			case i == n:
				cost[i][j] = (m - j) * 4
			case j == m:
				cost[i][j] = (n - i) * 4
			default:
				cost[i][j] = min(diff(i, j)+cost[i+1][j+1], 4+cost[i+1][j], 4+cost[i][j+1])
			}
		}
	}
	for i, j := 0, 0; i < n || j < m; {
		switch {
		case i < n && j < m && cost[i][j] == diff(i, j)+cost[i+1][j+1]:
			res.Rows = append(res.Rows, Row{hex.EncodeToString(at(original, i)), hex.EncodeToString(at(rebuilt, j))})
			i, j = i+1, j+1
		case i < n && cost[i][j] == 4+cost[i+1][j]:
			res.Rows = append(res.Rows, Row{Original: hex.EncodeToString(at(original, i))})
			i++
		default:
			res.Rows = append(res.Rows, Row{Rebuilt: hex.EncodeToString(at(rebuilt, j))})
			j++
		}
	}
	res.Wrong = cost[0][0]
	if lined := len(res.Rows) * 4; lined > 0 {
		res.Percent = (lined - res.Wrong) * 100 / lined
	}
	if res.OK {
		res.Percent = 100
	} else if res.Percent > 99 {
		res.Percent = 99
	}
	return res
}

// ParseOriginal reads original.hex: one "name bytes" line per piece.
func ParseOriginal(text string) (names []string, code map[string][]byte, err error) {
	code = map[string][]byte{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, digits, ok := strings.Cut(line, " ")
		b, herr := hex.DecodeString(strings.TrimSpace(digits))
		if !ok || herr != nil || len(b) == 0 || len(b)%4 != 0 {
			return nil, nil, fmt.Errorf("original.hex: bad line for %q", name)
		}
		names, code[name] = append(names, name), b
	}
	return names, code, nil
}

// Listing prints machine code in words. The recorder shows it to the AI; the app does not use it.
func Listing(code []byte) string {
	sign := map[Op]string{}
	for s, op := range binaryOps {
		sign[op] = s
	}
	var out strings.Builder
	for i := 0; i+3 < len(code); i += 4 {
		op, a, b, c := code[i], code[i+1], code[i+2], code[i+3]
		wide := int(int16(uint16(b)<<8 | uint16(c)))
		target := i/4 + 1 + wide
		text := "?"
		switch {
		case op == opLI:
			text = fmt.Sprintf("r%d = %d", a, wide)
		case op == opLD && wide < len(Globals):
			text = fmt.Sprintf("r%d = %s", a, Globals[wide])
		case op == opST && wide < len(Globals):
			text = fmt.Sprintf("%s = r%d", Globals[wide], a)
		case op == opMOV:
			text = fmt.Sprintf("r%d = r%d", a, b)
		case op == opBZ:
			text = fmt.Sprintf("if r%d == 0 goto %d", a, target)
		case op == opBNZ:
			text = fmt.Sprintf("if r%d != 0 goto %d", a, target)
		case op == opJMP:
			text = fmt.Sprintf("goto %d", target)
		case op == opRET:
			text = "return"
		case sign[op] != "":
			text = fmt.Sprintf("r%d = r%d %s r%d", a, b, sign[op], c)
		case sign[op-immediate] != "":
			text = fmt.Sprintf("r%d = r%d %s %d", a, b, sign[op-immediate], int8(c))
		}
		fmt.Fprintf(&out, "%2d: %02x %02x %02x %02x  %s\n", i/4, op, a, b, c, text)
	}
	return out.String()
}
