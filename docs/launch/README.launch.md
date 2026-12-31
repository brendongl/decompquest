<!-- The README for the launch release. It is not live. `python3 tools/build_site.py --set-mode launch` copies it over
README.md, and refuses while a PLACEHOLDER is left. Links are written for the top folder of the repository. -->

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="brand/decompquest-horizontal-dark.svg">
  <img src="brand/decompquest-horizontal-color.svg" width="440" alt="DecompQuest">
</picture>

# DecompQuest

**Put your leftover AI time to work.** DecompQuest is a free app for Windows and Linux. Your AI helps rebuild the code
of GameCube and Wii games, one small piece at a time. A piece counts only when it matches the original game exactly.

[**Download**](https://github.com/brendongl/decompquest/releases/latest) ·
[Website](https://decompquest.com/) ·
[Questions and answers](docs/FAQ.md) ·
[Discord](https://discord.gg/2g5baCEQGQ) ·
[How AI builds this app](https://decompquest.com/how-its-built.html)

<!-- PLACEHOLDER demo-recording: 30 to 60 second recording of the demo from the release build -->

## Try the demo first

Open the app and press **Try the demo**. It takes about a minute and needs no game, no AI account and no internet.
Your PC really builds and checks each piece of a tiny game we made ourselves. The AI's answers were recorded earlier,
and the demo says so.

## Work on a real game

You need:

- **A PC** with 64-bit Windows 11 or Linux, and about 20 GB free.
- **Your own copy** of a GameCube or Wii game on the list, as a disc image, in the exact version the project uses.
  The app tells you if yours is a different one.
- **An AI.** Claude Code or Codex, installed and signed in by you, or an API key.

Then:

1. **Download** the file for your computer and double-click it. Windows will probably warn you the first time.
   [Here is why](docs/FAQ.md#why-does-windows-warn-me-about-it).
2. **Install Claude Code (or Codex) and sign in there**, or paste an API key and set a weekly money limit. An API key is
   the clearest route [under the AI companies' rules](docs/FAQ.md#do-the-ai-plan-rules-allow-this).
3. **Pick a game** and add your copy of it.
4. **Press Start.** Watch the pieces turn green, and press Pause whenever you like.

## Teams that want your help

These teams said yes, in public, to checked work from DecompQuest users. The app lists them first, with a star.
The [website](https://decompquest.com/teams.html) always has the latest list.

<!-- teams:start -->
No team has said yes yet. [Be the first](https://decompquest.com/add.html).
<!-- teams:end -->

Your project belongs here? [Add one small file](https://decompquest.com/add.html). You set the limits and can stop any time.

## What "rebuilding" means

People write new source code that builds into exactly the same program as the original game. This is called matching
decompilation, or "decomp". It lets people understand, fix and preserve old games.

Your AI takes one function, a small job inside the game. DecompQuest then rebuilds the game itself from a clean copy.
It keeps the piece only if every byte matches, nothing else got worse and no forbidden shortcuts were used.

Finished pieces go to the project as one public request that says AI helped. The project's own people decide whether
to accept it.

## You stay in charge

- Nothing runs until you press Start. Opening the app or restarting your PC leaves it paused.
- A quarter of your AI week is kept for you, unless you change it.
- You choose how much processor, memory and disk it may use, and which folder.
- Your game file is never uploaded. The AI does see some of the game's code:
  [exactly what is sent](docs/FAQ.md#is-my-game-uploaded).
- Community counts are off unless you switch them on.

## What it cannot do yet

- Other consoles. Stretch Panic (PS2), Gex 64 (N64) and Champions of Norrath (PS2) are Linux-only experiments. See
  [console adapters](docs/console-adapters.md).
- Mac. There is no Mac download.
- Finish a game quickly. The AI gets stuck on many pieces and hands them back.
- Make a PC version. The result is source code, not a game you can play.

## Built by AI agents, in public

Agents write most of this app and review each other's work. Tests run on GitHub. A person signs and publishes every
release. The [public record](https://decompquest.com/how-its-built.html) lists every merged change,
including the ones held for a person and the ones where nobody recorded who did what.

## If you run a decompilation project

DecompQuest lists only projects that welcome AI help or already use it. Every hand-in says it was AI-assisted. To be
added or removed, or to pause new work, [open an issue](https://github.com/brendongl/decompquest/issues).

## Linux, Docker and building it yourself

```sh
chmod +x DecompQuest-linux-x64
./DecompQuest-linux-x64
```

On a computer without a screen, add `--no-window`, then open `http://localhost:6420` with the private link it prints.

```sh
docker run -d --name sparecycles --init --restart unless-stopped \
  --cpus 4 --memory 8g \
  -p 127.0.0.1:6420:6420 \
  -v sparecycles:/data \
  ghcr.io/brendongl/decompquest:preview
```

Open the private link from the container's log. Keep `127.0.0.1` unless you want other devices on your network to
reach the dashboard. Settings and work are kept in `/data`.

```sh
go build ./app          # the app (Go 1.22+)
go run ./scanner        # rebuild the project list (needs GITHUB_TOKEN)
```

## Contributing

Work by people and by AI is welcome under the same rules. Start with [CONTRIBUTING.md](CONTRIBUTING.md), give your
coding agent [AGENTS.md](AGENTS.md), and report security problems [privately](SECURITY.md).

Independent project, not affiliated with or endorsed by Anthropic, OpenAI or any game company. MIT licensed.
Fonts: Space Grotesk and JetBrains Mono (SIL OFL).
