<picture>
  <source media="(prefers-color-scheme: dark)" srcset="brand/spare-cycles-horizontal-dark.svg">
  <img src="brand/spare-cycles-horizontal-color.svg" width="440" alt="DecompQuest">
</picture>

# DecompQuest

[Website](https://decompquest.com/) · [Questions and answers](docs/FAQ.md) ·
[How AI builds this app](https://decompquest.com/how-its-built.html) · [Discord](https://discord.gg/2g5baCEQGQ)

> **Preview beta:** Docker and Linux only. It verifies work and saves it locally. Finished pieces can only go to a
> project whose team has agreed, and no team has yet. Windows test downloads are experimental, not supported releases. The hosted phone
> link and macOS releases are not part of this preview.

![A fighter punches a creature made of squares, and the squares turn green](docs/fight.gif)

*Real app footage, staged and sped up. Each creature is one piece of a game's code.*

**Put your leftover AI time to work.**
DecompQuest turns it into verified game decompilation ("decomp") work for open-source projects
that are rebuilding classic games, so they can be preserved and run anywhere, forever.

## Try it in a minute, without a game or an AI account

**[Try the demo in your browser](https://decompquest.com/try/)**. It rebuilds a small game made for DecompQuest and plays it as
the pieces come back. The AI's answers in the demo are recorded; the compiler and the byte check are real. The same demo
is in the app, under **Try the demo**.

**I'm looking for first testers.** Tell me where you got stuck, even if you gave up after two minutes: on
[Discord](https://discord.gg/2g5baCEQGQ) or in an [issue](../../issues/new/choose).

![The dashboard during a real shift](docs/dashboard.png)

*A real shift on 29 December 2026, with the app's own characters.*

## How it works

1. **Download** the file for your computer (see [Releases](../../releases)) and double-click it.
2. **Install Claude Code (or Codex) and sign in there**, or paste an API key (OpenRouter, Anthropic, OpenAI, Google,
   DeepSeek or any OpenAI-compatible service) with a weekly money cap. An API key is the clearest route under the AI
   companies' rules: [what we found](docs/FAQ.md#do-the-ai-plan-rules-allow-this).
3. **Set your limits.** How much CPU, memory and disk it may use, which folder, and how long each shift runs
   (1 h, 3 h, 5 h, custom, or until you stop it).
4. **Pick games.** Only projects that openly welcome AI help, or are already AI-assisted, are listed.
5. **Add your copy of the game.** Projects can't share game files, so the AI checks its work against yours.
   Your file never leaves your computer.
6. **Watch it move.** A dashboard on your PC and phone shows what your AI is doing, in plain words, and how
   many % of each game you've helped rebuild. In this preview, verified work stays on your computer.

## Watch the fight

The dashboard shows the work as a fight. Each creature is one function, and bigger functions are bigger creatures. A
combo is a real check of the AI's code. Squares turn green as the code gets closer, and a perfect match beats the
creature. Nothing is invented: when the AI gives up, the creature runs away.

![The fight scene with the app's own characters](docs/fight-scene.png)

With a supported GameCube game, the fighters, creatures and places come from **your own copy of that game**. The app
reads them from your disc file while you watch. They are never saved, uploaded, shared or shown through a link, and
this repository contains none. Four Swords Adventures has the full cast, with fighters or backdrops from Super Mario
Sunshine, Sonic Heroes, The Incredibles, Billy Hatcher, Crash Bandicoot and Geist. Other games use the app's own
characters.

## What does "helping" mean?

These projects are *matching decompilations*: people write C code that compiles to **exactly the same bytes**
as the original game. Every function that matches is a small, permanent piece of gaming history.

Your AI takes one function at a time. DecompQuest then **rebuilds the whole game itself** and only counts the
piece if it's a 100% byte-for-byte match, nothing else got worse, and no tricks were used (no hand-written
assembly, no edits to the project's tools). Verified pieces are saved locally. The app
sends work only to a project whose team has said yes, and only when you ask it to.

## Your AI comes first

- Starts when you press Start, even while you are using your computer.
- Pause whenever you want. Opening the app or restarting your computer leaves the shift paused.
- Keeps a share of your week untouched (default 25%) and stops there.
- With an API key: hard weekly money cap.

## Your computer, your limits

CPU and memory limits are enforced by the operating system where possible (Linux: systemd, Windows: job
objects; macOS: fewer parallel jobs and low priority). Disk use is capped and it pauses when the drive is
nearly full. Everything lives in the folder you choose.

## Check in from your phone

The Docker preview can be opened from a phone on the same trusted network. Anyone with the full keyed link can
pause and start your shift, so keep it to yourself; without the key the page is view-only. A hosted internet
link is planned but is not enabled in this preview.

## Install the dashboard as an app

Every build serves the same dashboard at `http://localhost:6420` (or the port you choose). In Chrome or Edge,
open that address and use **Install DecompQuest** in Settings or the browser's install button. The installed
PWA has its own window and keeps an offline status screen available if the local service stops.

Notifications are off by default. Press **Enable notifications** in Settings to get local alerts when a shift
starts or stops, a piece finishes, or something needs attention. These are local browser notifications while
DecompQuest is running, not remote push messages.

## Privacy

- Your AI login is handled by the official Claude Code / Codex tools. DecompQuest never reads or stores it.
- Your game file is never uploaded. The AI you choose does see some of the game's code: [exactly what is
  sent](docs/FAQ.md#is-my-game-uploaded).
- Stats are opt-in and are only counts (pieces finished, % added per project) for the community totals.

## Downloads

| System | File |
|---|---|
| Linux | `DecompQuest-linux-x64` (`chmod +x`, then run) |
| Docker / NAS | See the one-command setup below |

An unsigned `DecompQuest-windows-x64-experimental.exe` test download is provided separately in the release
assets. It cross-compiles and its embedded icon is checked, but opening the window, signing in and completing
a build on real Windows are **not yet verified**. macOS downloads are not included. Use Docker or Linux for
the supported preview.

### Docker / NAS

The safe local-only default is:

```sh
docker run -d --name sparecycles --init --restart unless-stopped \
  --cpus 4 --memory 8g \
  -p 127.0.0.1:6420:6420 \
  -v sparecycles:/data \
  ghcr.io/brendongl/decompquest:preview
```

Open the private keyed URL printed in the container log, using `localhost:6420`
when Docker runs on your computer. Without the key, even a published localhost
port is view-only: a proxy's Host header is not proof of who is connecting.
The `/data` volume keeps setup, downloaded tools and work across upgrades.
Change the CPU and memory values to the hard maximums you want Docker to enforce. Do not remove `127.0.0.1`
unless you intentionally want the dashboard reachable from your network; the hosted phone link is not
available yet.

For direct access from a phone on the same trusted LAN, publish `-p 16420:6420` (without the `127.0.0.1:`
prefix) and open the keyed LAN URL printed in the container log. Without the key the page is view-only. Plain
LAN HTTP is fine for viewing and control, but phone PWA installation and notifications require an HTTPS link.

Connect Claude or Codex from the setup screen. Their official login runs inside the container and is saved in
the `/data` volume. Never bake a login file into an image. For a temporary migration, mount the tool's login
directory at runtime only; a read-only mount cannot refresh an expired login.

### Linux

```sh
chmod +x DecompQuest-linux-x64
./DecompQuest-linux-x64
```

The native app opens the same `http://localhost:6420` dashboard. Servers without a desktop can use
`./DecompQuest-linux-x64 --no-window`; choose another port with `--port 16420`.

Unfinished GameCube and Wii projects built on the decomp-toolkit template and using an exact retail
`main.dol` checksum are supported. Linux x86-64/Docker also includes experimental, project-specific adapters
for **Stretch Panic (PS2, USA)** and **Gex 64 (N64, USA, Teraunce's AI-assisted fork)**. These are not generic
PS2/N64 support. Their original compilers and synthetic comparison tests have passed; full retail-input
builds have not yet been verified here. The app requires your own exact game file and a successful clean,
whole-game byte check before starting AI work. See [console adapters](docs/console-adapters.md) for evidence
and limitations. Other projects stay visible with the specific build/check support they need.

Projects shared as a [decompdecomp](https://github.com/n-delic/decompdecomp) save can be supported one reviewed
repository at a time. The first is **Champions of Norrath (PS2, USA)**. It needs Linux x86-64 with bubblewrap and
your own disc image. Each function is compiled with the game's original compilers and compared byte for byte,
so there is no whole-game build. Matches are handed in as one pull request per batch from your own GitHub account.

## For project maintainers

DecompQuest checks decomp.fun, the broader unbaked.games catalogue and GitHub, then only lists projects whose
own docs welcome AI contributions or that are already AI-assisted (see `registry/projects.json` and the
`scanner/` that builds it every week). It never works on files someone
has claimed in an open issue, sends at most one open pull request per contributor per project, and every
submission says it was AI-assisted. Want your project added or removed? Open an issue.

## Building from source

```sh
go build ./app          # the app (Go 1.22+)
go build ./relay        # the self-hostable link/stats/bot server
go run ./scanner        # rebuild the project list (needs GITHUB_TOKEN)
```

## Help and chat

Stuck, or something broke? Ask in **#help** on the [DecompQuest Discord](https://discord.gg/2g5baCEQGQ). An AI helper answers first, a person can
step in, and it can turn a real problem into an issue here if you agree. Please don't post game files or links to them.

## Contributing

Human-written and AI-assisted contributions are welcome. Start with [CONTRIBUTING.md](CONTRIBUTING.md),
follow [AGENTS.md](AGENTS.md) when using a coding agent, and use the structured issue forms. Pull requests run
the complete fork-safe test suite on GitHub-hosted runners. Please report security problems privately as
described in [SECURITY.md](SECURITY.md).

Clear routine issues may be triaged, implemented, tested, repaired and merged by the bounded maintainer.
Documentation needs two fresh file-confined approvals; routine product code needs a third test-integrity
review. The owner-only controls in [maintainer/README.md](maintainer/README.md) always wait for a person.

Independent project, not affiliated with or endorsed by Anthropic or OpenAI. MIT licensed. Fonts: Space Grotesk and JetBrains Mono (SIL OFL).
