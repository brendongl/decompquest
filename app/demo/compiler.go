// Package demo is the one-minute demo: a small game of our own, a small C compiler and a byte checker.
//
// Why our own compiler: the demo has to work the same on every computer with no download, no
// separate program for antivirus software to question, and no licence paperwork for a bundled
// binary. So the compiler is a few hundred lines of Go inside the app. It is a real compiler
// (C text in, machine code out), but only for the DQ-1, a make-believe console described in
// README.md. The app must never suggest that it is the compiler of a real console.
//
// Nothing in this package touches files, the network, other programs or the app's settings.
package demo

import (
	"fmt"
	"strconv"
	"strings"
)

// Limits keep an edited piece small. They are far above anything the demo game needs.
const (
	MaxSource = 4096
	maxDepth  = 60
	maxCode   = 512 // instructions
	registers = 16
)

// Op is the first byte of a DQ-1 instruction. Every instruction is four bytes.
type Op = byte

const (
	opLI  Op = 0x10 // rd = 16-bit number
	opLD  Op = 0x11 // rd = memory[address]
	opST  Op = 0x12 // memory[address] = rs
	opMOV Op = 0x13 // rd = ra
	opBZ  Op = 0x20 // if ra == 0, jump
	opBNZ Op = 0x21 // if ra != 0, jump
	opJMP Op = 0x22 // jump
	opRET Op = 0x2F // return; the answer is in r0

	// Arithmetic: rd = ra op rb. Adding immediate makes the last byte a small signed number.
	opADD     Op = 0x40
	immediate Op = 0x20
)

// The order is part of the machine: demo.js uses the same numbers.
var binaryOps = map[string]Op{
	"+": 0x40, "-": 0x41, "*": 0x42, "/": 0x43, "%": 0x44, "&": 0x45, "|": 0x46, "^": 0x47,
	"<<": 0x48, ">>": 0x49, "<": 0x4A, "<=": 0x4B, "==": 0x4C, "!=": 0x4D, ">": 0x4E, ">=": 0x4F,
}

// Globals are the game's variables, one memory slot each, in address order.
var Globals = []string{"scroll", "hero_y", "speed", "on_roof", "button", "ground", "score", "streak", "steam"}

type token struct {
	kind string // "num", "name", "op", "end"
	text string
	num  int32
	line int
}

type compileError struct{ msg string }

func (e compileError) Error() string { return e.msg }

func fail(line int, format string, args ...any) {
	panic(compileError{fmt.Sprintf("Line %d: ", line) + fmt.Sprintf(format, args...)})
}

func isLetter(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func lex(src string) []token {
	var out []token
	line := 1
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case strings.HasPrefix(src[i:], "//"):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case strings.HasPrefix(src[i:], "/*"):
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				fail(line, "this note is never closed with */")
			}
			line += strings.Count(src[i:i+2+end], "\n")
			i += end + 4
		case isLetter(c):
			j := i
			for j < len(src) && (isLetter(src[j]) || isDigit(src[j])) {
				j++
			}
			out = append(out, token{kind: "name", text: src[i:j], line: line})
			i = j
		case isDigit(c):
			j := i
			for j < len(src) && (isLetter(src[j]) || isDigit(src[j])) {
				j++
			}
			n, err := strconv.ParseInt(src[i:j], 0, 32)
			if err != nil {
				fail(line, "%q is not a number this console understands", src[i:j])
			}
			out = append(out, token{kind: "num", text: src[i:j], num: int32(n), line: line})
			i = j
		default:
			op := ""
			for _, o := range []string{"<<=", ">>=", "<<", ">>", "<=", ">=", "==", "!=", "&&", "||", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "++", "--"} {
				if strings.HasPrefix(src[i:], o) {
					op = o
					break
				}
			}
			if op == "" && strings.IndexByte("+-*/%&|^<>=!~?:;,(){}", c) >= 0 {
				op = string(c)
			}
			if op == "" {
				fail(line, "unexpected character %q", string(c))
			}
			out = append(out, token{kind: "op", text: op, line: line})
			i += len(op)
		}
	}
	return append(out, token{kind: "end", text: "the end of the code", line: line})
}

type node struct {
	kind    string // "num", "var", "bin", "not", "and", "or", "pick"
	op      string
	num     int32
	name    string
	line    int
	a, b, c *node
}

type instr [4]byte

type compiler struct {
	toks  []token
	pos   int
	depth int
	regs  map[string]byte
	next  int // next free register
	code  []instr
}

// Compile turns the C text of one function into DQ-1 machine code.
func Compile(name, src string) (code []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			ce, ok := r.(compileError)
			if !ok {
				panic(r)
			}
			code, err = nil, ce
		}
	}()
	if len(src) > MaxSource {
		return nil, compileError{"That is too much code for one piece of this demo."}
	}
	c := &compiler{toks: lex(src), regs: map[string]byte{}}
	c.function(name)
	for _, in := range c.code {
		code = append(code, in[:]...)
	}
	return code, nil
}

func (c *compiler) peek() token { return c.toks[c.pos] }
func (c *compiler) take() token {
	t := c.toks[c.pos]
	if t.kind != "end" {
		c.pos++
	}
	return t
}
func (c *compiler) is(text string) bool {
	t := c.peek()
	return t.text == text && (t.kind == "op" || t.kind == "name")
}
func (c *compiler) accept(text string) bool {
	if c.is(text) {
		c.pos++
		return true
	}
	return false
}
func (c *compiler) expect(text string) {
	if !c.accept(text) {
		fail(c.peek().line, "expected %q but found %q", text, c.peek().text)
	}
}
func (c *compiler) enter() {
	if c.depth++; c.depth > maxDepth {
		fail(c.peek().line, "this code is nested too deeply")
	}
}
func (c *compiler) leave() { c.depth-- }

var reserved = map[string]bool{"int": true, "void": true, "if": true, "else": true, "while": true, "return": true}

func (c *compiler) name() token {
	t := c.take()
	if t.kind != "name" || reserved[t.text] {
		fail(t.line, "expected a name but found %q", t.text)
	}
	return t
}

func (c *compiler) emit(op, a, b, d byte) int {
	if len(c.code) >= maxCode {
		fail(c.peek().line, "that is too much code for one piece of this demo")
	}
	c.code = append(c.code, instr{op, a, b, d})
	return len(c.code) - 1
}
func (c *compiler) emitWide(op, a byte, v int32) int { return c.emit(op, a, byte(v>>8), byte(v)) }

// land points an earlier jump at the next instruction.
func (c *compiler) land(at int) { c.jumpTo(at, len(c.code)) }
func (c *compiler) jumpTo(at, target int) {
	d := int16(target - at - 1)
	c.code[at][2], c.code[at][3] = byte(uint16(d)>>8), byte(d)
}

func (c *compiler) temp() byte {
	if c.next >= registers {
		fail(c.peek().line, "this line needs more working space than the console has")
	}
	c.next++
	return byte(c.next - 1)
}

func (c *compiler) function(want string) {
	answers := !c.accept("void")
	if answers {
		c.expect("int")
	}
	if t := c.name(); t.text != want {
		fail(t.line, "this piece must be called %s", want)
	}
	c.expect("(")
	if !c.accept("void") && !c.is(")") {
		for {
			c.expect("int")
			c.declare(c.name())
			if !c.accept(",") {
				break
			}
		}
	}
	c.expect(")")
	c.block()
	if t := c.peek(); t.kind != "end" {
		fail(t.line, "unexpected %q after the end of the piece", t.text)
	}
	c.emit(opRET, 0, 0, 0)
	// A closing return is only needed when something can still reach the end.
	if n := len(c.code); n > 1 && c.code[n-2][0] == opRET && !c.jumpsTo(n-1) {
		c.code = c.code[:n-1]
	} else if answers {
		fail(c.peek().line, "%s can reach its end without returning an answer", want)
	}
}

func (c *compiler) jumpsTo(target int) bool {
	for i, in := range c.code {
		if in[0] >= opBZ && in[0] <= opJMP && i+1+int(int16(uint16(in[2])<<8|uint16(in[3]))) == target {
			return true
		}
	}
	return false
}

func (c *compiler) declare(t token) byte {
	if _, dup := c.regs[t.text]; dup {
		fail(t.line, "%s is already in use", t.text)
	}
	r := c.temp()
	c.regs[t.text] = r
	return r
}

func (c *compiler) block() {
	c.expect("{")
	for !c.accept("}") {
		if c.peek().kind == "end" {
			fail(c.peek().line, "a closing } is missing")
		}
		c.statement()
	}
}

func (c *compiler) statement() {
	c.enter()
	defer c.leave()
	switch {
	case c.is("{"):
		c.block()
	case c.accept(";"):
	case c.accept("int"):
		for {
			t := c.name()
			r := c.declare(t)
			if c.accept("=") {
				c.into(r, c.expr())
			}
			if !c.accept(",") {
				break
			}
		}
		c.expect(";")
	case c.accept("if"):
		c.expect("(")
		cond := c.expr()
		c.expect(")")
		out := c.branch(cond, false)
		c.statement()
		if c.accept("else") {
			skip := -1
			if c.code[len(c.code)-1][0] != opRET || c.jumpsTo(len(c.code)) {
				skip = c.emit(opJMP, 0, 0, 0)
			}
			c.landAll(out)
			c.statement()
			if skip >= 0 {
				c.land(skip)
			}
			return
		}
		c.landAll(out)
	case c.accept("while"):
		c.expect("(")
		top := len(c.code)
		cond := c.expr()
		c.expect(")")
		out := c.branch(cond, false)
		c.statement()
		c.jumpTo(c.emit(opJMP, 0, 0, 0), top)
		c.landAll(out)
	case c.accept("return"):
		if !c.is(";") {
			c.into(0, c.expr())
		}
		c.expect(";")
		c.emit(opRET, 0, 0, 0)
	default:
		c.assignment()
		c.expect(";")
	}
}

func (c *compiler) assignment() {
	t := c.name()
	me := &node{kind: "var", name: t.text, line: t.line}
	op := c.take()
	var value *node
	switch {
	case op.text == "=":
		value = c.expr()
	case op.text == "++" || op.text == "--":
		value = binary(op.text[:1], me, &node{kind: "num", num: 1, line: t.line})
	case op.kind == "op" && len(op.text) >= 2 && strings.HasSuffix(op.text, "=") && binaryOps[strings.TrimSuffix(op.text, "=")] != 0 && binaryOps[op.text] == 0:
		value = binary(strings.TrimSuffix(op.text, "="), me, c.expr())
	default:
		fail(op.line, "expected = after %s but found %q", t.text, op.text)
	}
	if r, ok := c.regs[t.text]; ok {
		c.into(r, value)
		return
	}
	addr := globalAddress(t.text)
	if addr < 0 {
		fail(t.line, "the game has nothing called %s", t.text)
	}
	mark := c.next
	r := c.value(value)
	c.emitWide(opST, r, int32(addr))
	c.next = mark
}

func globalAddress(name string) int {
	for i, g := range Globals {
		if g == name {
			return i
		}
	}
	return -1
}

// ---------- expressions: C's usual order of operations ----------

var levels = [][]string{{"|"}, {"^"}, {"&"}, {"==", "!="}, {"<", "<=", ">", ">="}, {"<<", ">>"}, {"+", "-"}, {"*", "/", "%"}}

func (c *compiler) expr() *node {
	c.enter()
	defer c.leave()
	cond := c.or()
	if !c.is("?") {
		return cond
	}
	line := c.take().line
	a := c.expr()
	c.expect(":")
	return &node{kind: "pick", a: cond, b: a, c: c.expr(), line: line}
}
func (c *compiler) or() *node {
	n := c.and()
	for c.is("||") {
		line := c.take().line
		n = &node{kind: "or", a: n, b: c.and(), line: line}
	}
	return n
}
func (c *compiler) and() *node {
	n := c.level(0)
	for c.is("&&") {
		line := c.take().line
		n = &node{kind: "and", a: n, b: c.level(0), line: line}
	}
	return n
}
func (c *compiler) level(i int) *node {
	if i == len(levels) {
		return c.unary()
	}
	n := c.level(i + 1)
	for {
		found := ""
		for _, op := range levels[i] {
			if c.peek().kind == "op" && c.peek().text == op {
				found = op
			}
		}
		if found == "" {
			return n
		}
		c.take()
		n = binary(found, n, c.level(i+1))
	}
}
func (c *compiler) unary() *node {
	c.enter()
	defer c.leave()
	t := c.take()
	switch {
	case t.kind == "num":
		return &node{kind: "num", num: t.num, line: t.line}
	case t.text == "(" && t.kind == "op":
		n := c.expr()
		c.expect(")")
		return n
	case t.text == "-" && t.kind == "op":
		return binary("-", &node{kind: "num", line: t.line}, c.unary())
	case t.text == "~" && t.kind == "op":
		return binary("^", c.unary(), &node{kind: "num", num: -1, line: t.line})
	case t.text == "!" && t.kind == "op":
		return &node{kind: "not", a: c.unary(), line: t.line}
	case t.kind == "name" && !reserved[t.text]:
		return &node{kind: "var", name: t.text, line: t.line}
	}
	fail(t.line, "expected a value but found %q", t.text)
	return nil
}

func binary(op string, a, b *node) *node {
	if a.kind == "num" && b.kind == "num" {
		return &node{kind: "num", num: Arith(binaryOps[op], a.num, b.num), line: a.line}
	}
	return &node{kind: "bin", op: op, a: a, b: b, line: a.line}
}

// Arith is what the console's arithmetic instructions do. Numbers are 32-bit and wrap around.
func Arith(op Op, a, b int32) int32 {
	yes := func(v bool) int32 {
		if v {
			return 1
		}
		return 0
	}
	switch op {
	case 0x40:
		return a + b
	case 0x41:
		return a - b
	case 0x42:
		return a * b
	case 0x43:
		if b == 0 {
			return 0
		}
		return a / b
	case 0x44:
		if b == 0 {
			return 0
		}
		return a % b
	case 0x45:
		return a & b
	case 0x46:
		return a | b
	case 0x47:
		return a ^ b
	case 0x48:
		return a << uint(b&31)
	case 0x49:
		return a >> uint(b&31)
	case 0x4A:
		return yes(a < b)
	case 0x4B:
		return yes(a <= b)
	case 0x4C:
		return yes(a == b)
	case 0x4D:
		return yes(a != b)
	case 0x4E:
		return yes(a > b)
	case 0x4F:
		return yes(a >= b)
	}
	return 0
}

// value puts n in some register: a local variable stays where it is, anything else gets a fresh one.
func (c *compiler) value(n *node) byte {
	if n.kind == "var" {
		if r, ok := c.regs[n.name]; ok {
			return r
		}
	}
	r := c.temp()
	c.into(r, n)
	return r
}

// into computes n and leaves the answer in register r.
func (c *compiler) into(r byte, n *node) {
	c.enter()
	defer c.leave()
	mark := c.next
	defer func() { c.next = mark }()
	switch n.kind {
	case "num":
		if n.num < -32768 || n.num > 32767 {
			fail(n.line, "%d is too big for this console", n.num)
		}
		c.emitWide(opLI, r, n.num)
	case "var":
		if from, ok := c.regs[n.name]; ok {
			if from != r {
				c.emit(opMOV, r, from, 0)
			}
			return
		}
		addr := globalAddress(n.name)
		if addr < 0 {
			fail(n.line, "the game has nothing called %s", n.name)
		}
		c.emitWide(opLD, r, int32(addr))
	case "bin":
		a := c.value(n.a)
		if n.b.kind == "num" && n.b.num >= -128 && n.b.num <= 127 {
			c.emit(binaryOps[n.op]+immediate, r, a, byte(n.b.num))
			return
		}
		b := c.value(n.b)
		c.emit(binaryOps[n.op], r, a, b)
	case "pick":
		out := c.branch(n.a, false)
		c.into(r, n.b)
		skip := c.emit(opJMP, 0, 0, 0)
		c.landAll(out)
		c.into(r, n.c)
		c.land(skip)
	default: // and, or, not: 1 when true, 0 when false
		out := c.branch(n, false)
		c.emitWide(opLI, r, 1)
		skip := c.emit(opJMP, 0, 0, 0)
		c.landAll(out)
		c.emitWide(opLI, r, 0)
		c.land(skip)
	}
}

// branch jumps away when n is true (or false) and falls through otherwise. It returns the jumps to aim.
func (c *compiler) branch(n *node, when bool) []int {
	c.enter()
	defer c.leave()
	switch n.kind {
	case "not":
		return c.branch(n.a, !when)
	case "and", "or":
		if (n.kind == "or") == when { // either side decides
			out := c.branch(n.a, when)
			return append(out, c.branch(n.b, when)...)
		}
		skip := c.branch(n.a, !when)
		out := c.branch(n.b, when)
		c.landAll(skip)
		return out
	}
	mark := c.next
	r := c.value(n)
	c.next = mark
	op := opBZ
	if when {
		op = opBNZ
	}
	return []int{c.emit(op, r, 0, 0)}
}

func (c *compiler) landAll(at []int) {
	for _, i := range at {
		c.land(i)
	}
}
