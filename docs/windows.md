# DecompQuest on Windows

## What the app does on a new PC

1. **First double-click.** The downloaded `.exe` copies itself to `%LOCALAPPDATA%\Programs\DecompQuest`, adds a
   Start-menu shortcut and an entry in "Installed apps", starts the installed copy and exits. Everything is for
   this user only, so Windows never asks for an administrator. If copying is not possible, the app simply runs
   from where it is.
2. **Opening it again** brings back the same window. There is only ever one copy running.
3. **Opening a newer download** replaces the installed copy (never during a shift). Opening an older download
   does not undo an update.
4. **Tools are fetched when needed**, into `%APPDATA%\SpareCycles\tools`, with their size shown: Python and ninja
   (about 40 MB), the AI tool (Codex about 200 MB, Claude about 310 MB), and, inside the first build of a game,
   that project's own compilers (about 100 MB). Git, WSL, Docker and a terminal are not needed.
5. **Uninstall** removes the app, its shortcut and the downloaded tools. Settings and finished work stay, and the
   window that asks says where they are.

Options for testing: any command-line option skips the install (`--portable` does only that), and
`--uninstall --quiet` removes the app without asking.

## Windows details the code takes care of

| Problem | What we do |
| :- | :- |
| The virus scanner holds new files open for a moment | Moves and replacements are retried for up to 5 seconds |
| The original compilers cannot start from a folder with letters like é | The work folder defaults to a plain one (`C:\DecompQuest` if the user name has such letters); others are refused with a reason |
| Python assumes an old code page | Every tool runs with `PYTHONUTF8=1` |
| A brand-new PC may lack the certificates Python needs | `certifi` is installed and used for the projects' own downloads |
| Terminal windows flashing up | Child programs start without a window |
| Pausing must stop everything | Each program runs in a job object with the user's CPU and memory limits; ending the job ends the whole tree |
| npm installs the AI tools as `.cmd` scripts, which garble long instructions | Only real `.exe` tools are used; otherwise the app installs the official one |
| No AI tool can be stopped from reading other files on Windows without administrator setup | The AI gets no commands and no file tools of its own, only six small ones the app serves (see [console-adapters.md](console-adapters.md#what-an-ai-session-can-reach)) |
| Codex has no sandbox on Windows unless one is chosen | The app selects the one that needs no administrator, set to read-only, as a second barrier |
| The AI writes Windows line endings | They are changed back to the project's own before checking |

**Smart App Control** (Windows 11, on by default on some new PCs) only runs programs that are signed or widely known.
Microsoft says the check covers every program, not just downloads, so it may block the unsigned original compilers
however DecompQuest itself is signed or installed, Store included. When that happens the app pauses and says so.
Whether it really blocks them needs a PC with the setting on; hosted machines do not have it.

Paths longer than 260 characters still break the old compilers. The default folder leaves plenty of room; a deeply
nested one may not.

## The automatic test

`.github/workflows/windows.yml` runs on GitHub's hosted Windows machines, without secrets. `tools/windows_e2e.py`
uses the real app like a new user, with an original 800-byte test game (`tools/windows_fixture/`). The AI is a
stand-in with prepared answers, some wrong on purpose; the build, the check and the verdict are the app's own. The
real Claude Code and Codex are also installed by the app and started with its options, against a server that is not
an AI, to check they offer nothing but the app's six tools. A second job installs an unsigned release from a file
marked as downloaded, updates it, and undoes a broken update; then it repeats that with a throwaway signature.

The compilers are the ones the project template downloads for every contributor. They are old commercial tools that
the decompilation community hosts; there is no licence text with them that grants CI use, so we do not store, cache
or upload them. A free compiler cannot replace them: the point of the check is that this exact compiler produces
the same bytes.

### What it cannot show

- Hosted machines run Windows Server 2025, not Windows 11, and already have many system certificates.
- The "Run anyway" click is skipped with a Windows switch that means the same; the test then checks everything after
  it. The hosted machine shows no warning at all, even for a file marked as
  downloaded, so the warning itself has not been seen.
- Signing in to Claude or ChatGPT, and real AI sessions, need an account.
- No real game disc is used.

### By hand, on a real Windows 11 PC, before launch

1. Download the release in Edge. Write down every message shown when opening it, and that
   "More info", "Run anyway" starts the app (see [windows-signing.md](windows-signing.md)).
2. Double-click. The app opens; no administrator prompt; it is in the Start menu.
3. Sign in to Claude, then ChatGPT. Close and reopen: still signed in.
4. Use "Choose…" for the work folder: the window appears in front.
5. Add a real game, start a shift, wait for one piece at 100%.
6. Pause: Task Manager shows no compilers or AI tools left after a few seconds.
7. Repeat step 5 on a PC with Smart App Control on (Windows Security, App & browser control).
8. Restart the PC with "Start with Windows" on. Then uninstall from Settings.
