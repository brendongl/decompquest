# Project-specific console adapters

Console names do not define a build system. Every enabled adapter needs a reviewed project revision,
input identity, toolchain, progress report and independent full-output check. A downloaded catalogue
cannot supply executable build commands. New adapters are compiled into DecompQuest; older clients
keep those catalogue entries disabled instead of trying the GameCube toolchain on them.

## Experimental Linux x86-64 / Docker adapters

- **Stretch Panic (PS2 USA)**: `Harskov/stretch-panic-usa`, revision
  `c15ef04dd7e702d4c1dfb7b31e2a1f75d7208684`. Accepts the exact USA executable
  `SLUS_201.82`, an ELF copy, or a standard ISO9660 disc containing that executable.
  The bounded ISO reader does not extract other disc files. The project's pinned original compiler
  runs through wibo. Verification compares the rebuilt loaded image against its reviewed SHA-1,
  not incidental ELF-container metadata. Source changes also pass the project's C lint.
- **Gex 64 (N64 USA)**: `Teraunce/Gex64Decomp`, revision
  `2d4084ed8dc7fe887c89884cea0a91970eee979e`. Accepts `.z64`, `.v64` and `.n64`, normalizes
  byte order in a private copy, and checks the exact original ROM hash. The original remains untouched.
  The reviewed source downloader excludes the separate `src/Findings` research/assets directory entirely.
  Verification independently hashes the rebuilt whole ROM. Original-assembly placeholders never count
  as newly decompiled C, even when objdiff reports identical bytes.

Both use fresh verifier directories and accept only source edits under `src/`. Build configuration,
headers, tools, original assembly and hashes cannot be changed by a candidate. A successful compiler
exit, stale report or `.ok` file is not proof of matching. An input/hash/build failure stops before AI work.
Current catalogue permission must also allow AI work; a compiled recipe cannot override a refusal.

These original compiler packages require Linux x86-64. Native Windows, macOS and ARM64 builds do not
enable them. Use the x86-64 Docker image on a compatible host; importing a file alone does not add a
compiler to another platform.

## Evidence and remaining checks

Synthetic, independently authored test programs have been compiled using both projects' actual pinned
toolchains in isolated containers. Both distinguish identical from changed instructions. PS2's loaded-image
gate rejects a modified synthetic ELF; N64's compiler, comparison, linker and binary conversion execute.
Automated tests cover malformed imports, byte swapping, exact hashes, cancellation, preservation of the
previous import, storage limits, ISO directory bounds, source-download integrity and policy enforcement.

**Missing evidence:** neither complete adapter has yet built a user-owned retail game input end to end.
They remain experimental until that evidence exists. No game images or extracted game assets are bundled
or downloaded, and no upstream submission has been made by these tests.

## Why some Xbox entries remain unavailable

The catalogue distinguishes original Xbox from Xbox 360. The reviewed candidates do not yet provide a
single usable, redistributable matching-build pipeline:

- Crackdown 2 requires the proprietary Xbox 360 XDK 9328 and its exact updated original input.
- Top Spin 4 has object-level comparisons but no reviewed complete XEX relink/check pipeline.
- Rock Band 3 needs additional compiler/CRT trees and project-specific regression checks.
- Halo CEA is a nonmatching research project rather than a byte-perfect build target.
- Scarface uses a different primary target/toolchain and project-specific checking.

Their rows explain the specific missing prerequisite. They are not enabled merely by changing a label.
Other PS2 and N64 repositories likewise need their own adapters and contribution-policy review.

## decompdecomp saves

A decompdecomp save holds one C file per function and no build system, so the adapter drives decompdecomp's own
library (pinned to the revision the save's verifier uses). `app/decompdecomp/dq_dd.py` imports the player's disc
once, hands out one function at a time, judges the AI's file in decompdecomp's bubblewrap sandbox and writes the
save's `decompdecomp.json` for hand-in. The AI session can only see its own work folder. Only repositories listed
in `app/decompdecomp.go` are enabled, and both repository and game fingerprint must match.

Not covered: game behaviour is not tested, and a save that needs non EE-GCC compilers or another console needs
its own review.

## Primary sources

- [Stretch Panic pinned source and instructions](https://github.com/Harskov/stretch-panic-usa/tree/c15ef04dd7e702d4c1dfb7b31e2a1f75d7208684)
- [Gex fork pinned build files](https://github.com/Teraunce/Gex64Decomp/tree/2d4084ed8dc7fe887c89884cea0a91970eee979e)
- [Gex fork's own AI-assistance disclosure](https://github.com/Teraunce/Gex64Decomp/commit/f551c66706fab742625ec1049588e211544d82d9)

The original Gex repository linking to an AI-assisted fork is not treated as permission to submit AI
work back to the original repository.

With `"workers": N` in the settings (up to 32), N functions are worked on at once, each in its own folder and
under its own name in the database. The AI never runs the compiler itself: the app compiles a copy of
`attempt.c` in decompdecomp's sandbox and hands back the answer. With Codex the check script leaves a request in
the folder, and Codex runs inside its own sandbox (no network; reads limited to its folder and the app's tools).
With Claude or an API key the session works as described below.
Import and sync use the overlay unit to distinguish functions that share an address. They correct the names
in place, keeping matches and attempts with the original code. The app skips unresolved overlay names and
code fragments that no C can produce.

With Codex, an attempt that reaches 90% gets one more session with more reasoning, and the higher-scoring file
is kept.

After a verified match, the app can add one compiler observation from the worker to the project's local
`knowledge.md` for future sessions. It keeps up to 64 distinct observations, each one plain-text line of at
most 400 bytes. The match verifies the code only. Workers treat observations as untrusted hints, and the app
leaves them out of hand-ins.

## What an AI session can reach

Anything an AI tool opens is sent to the company behind it, so a session gets no commands, no file access and no
web of its own. The tool starts in an empty folder, and the app serves it six tools on `127.0.0.1` for the length of
the session: `list_files`, `read_file`, `search`, `edit_file`, `write_file` and `check` (`app/confine.go`,
`app/confine_run.go`). They see one folder, `src/`, which holds the project's public source and
`.sparecycles/target.s`: the original assembly of the one function, plus the data blocks it names.

- `orig/` and `build/` exist only in `verify/`, where the app itself runs every check and returns the result.
- Only source files can be written, and a new `#include` cannot point outside the project, because compiler errors
  quote the file they complain about.
- A version of an AI tool without the options this needs is refused, and a session that offers any other tool is
  stopped.
- `DQ_INSTALLED_AI=1 go test ./app -run InstalledAI` checks the Claude Code and Codex on this computer against a
  stand-in server, without an account. `DQ_REAL_AI=claude` or `codex` runs one small real session.
