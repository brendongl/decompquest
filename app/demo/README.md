# The one-minute demo

**Kettle Hop** is a small game made for DecompQuest: Dot, a copper kettle, hops over rooftops at night
collecting sugar cubes. The name, character, drawings and code are our own. No real game is involved.

## What is real and what is recorded

- **Recorded:** the AI's answers (`answers.json`). `tools/demo/record.py` showed the original machine code to
  the model named in that file, without the C source, and saved what it wrote, misses included. A few pieces
  were recorded again after the game or the rules changed. The page labels every answer as recorded.
- **Real, every time:** the app compiles each answer and compares every byte with `original.hex`. No result is
  stored. A piece turns green only when all bytes are equal.
- **The game** runs the bytes that come back from the compiler, one piece at a time, in `webui/static/demo.js`.
  That page does the drawing; the rebuilt pieces decide heights, movement, hopping, catching, score and colours.

The demo uses no network, starts no other program and writes nothing. View-only visitors cannot run it.

## Why our own compiler

We looked at shipping TinyCC. It is good, but it is LGPL and would mean three more binaries to build, pin,
sign and offer source for, plus a second program for Windows to be suspicious of. `compiler.go` is a few hundred
lines, works the same on every system and adds nothing to install. The price is that it builds only for the
**DQ-1, a make-believe console**. Never describe it as the compiler of a real console.

## The DQ-1

Sixteen 32-bit registers, r0 to r15, and one memory slot for each game variable (`Globals` in `compiler.go`).
Every instruction is four bytes: what to do, then three small numbers. Parameters arrive in r0, r1, r2 and the
answer goes back in r0. Jumps count instructions from the next one.

| Bytes | Meaning |
|---|---|
| `10 rd hi lo` | rd = 16-bit signed number |
| `11 rd hi lo` / `12 rs hi lo` | load / store a game variable |
| `13 rd ra 00` | rd = ra |
| `20 ra hi lo` / `21 ra hi lo` | jump if ra is zero / is not zero |
| `22 00 hi lo` | jump |
| `2f 00 00 00` | return |
| `40..4f rd ra rb` | rd = ra op rb, for `+ - * / % & | ^ << >> < <= == != > >=` in that order |
| `60..6f rd ra n` | the same, with a small signed number instead of rb |

Dividing by zero gives zero. The C it accepts: `int` variables and parameters, game variables, numbers,
arithmetic, comparisons, `! && || ?:`, assignment, `if`, `else`, `while` and `return`.

## Changing the demo

1. Edit `original/game.c`, then `go run ./tools/demo build`.
2. Record new answers for changed pieces: `python3 tools/demo/record.py --only NAME`. Do not write them by hand.
3. `go test ./app/demo ./app` and `python3 tools/demo/ui_test.py --app-bin <built app>`.
