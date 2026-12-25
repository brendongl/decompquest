# Questions and answers

Plain answers about DecompQuest. Where something is uncertain or not finished, it says so.

## Is this legal?

**This is not legal advice, and nobody can promise you a yes that covers every country.** Here are the facts.

- DecompQuest does not contain, link to or download games. You use your own copy.
- The projects it helps publish code that people and AI wrote to do the same job as the original program. They do
  not publish the game's art, music or levels, and you need your own copy to build anything.
- Most of these projects are not approved by the companies that own the games. A company can object, and some have:
  Take-Two sued the makers of a rebuilt Grand Theft Auto III in 2021 and
  [dropped the case in 2023](https://www.pcgamer.com/take-two-dismisses-lawsuit-against-grand-theft-auto-modders/).
- The rules on copying a disc you own and on studying a program differ from country to country.

If you need certainty for your situation, ask a lawyer where you live.

## Is my game uploaded?

**DecompQuest never uploads your game file.** It is opened, checked and used on your own computer. The app never
puts it in a hand-in either.

The AI does need to see some of the game's code, or it could not rebuild it. When a piece is being worked on, this
goes to the AI company you chose:

- the instructions: the name of the game, and which function to rebuild
- the original machine code of that function, written out as text, which your computer makes from your copy
- the project's public source code and notes, as far as the AI opens them
- the AI's own attempts, and the results of the check after each one

One limit you should know about: for GameCube and Wii projects, the folder the AI works in also holds the files
unpacked from your disc, because the project needs them to rebuild the game. The AI is not asked to open them, and
its web tools are switched off, but today the app does not lock those files away from it.

Your AI tool talks to its own company under your account and that company's privacy terms.

## What else does it send over the internet?

- **GitHub:** it downloads the project, the list of projects and update information.
- **Tool makers:** it downloads the build tools, and the AI tool if you ask it to.
- **Counts, only if you switch them on:** a random install number and, for each game, how many pieces you handed in
  and how much they added. This is off unless you turn it on.
- **Your finished pieces, when hand-in is on:** the rebuilt source code goes to the project as a public GitHub pull
  request that says it was AI-assisted, with your GitHub name or nickname. The 0.1 previews cannot send anything.

It never reads your Claude or ChatGPT login. The official tool keeps that. If you paste an API key, it is saved in
DecompQuest's settings on your computer and used only to reach the AI service you picked.

## What does it cost?

DecompQuest is free and open source. You pay only for the AI you already use: a Claude or ChatGPT plan, or an API
key that charges for what it uses. With an API key you set a weekly money limit, $5 unless you change it.

## Will it eat my AI plan?

It uses your plan's allowance, and big or stubborn pieces use a lot. You are in control of how much:

- It works only after you press Start, and stops when you press Pause.
- It keeps part of your week for you, 25% unless you change it.
- With an API key, it starts nothing new once your weekly money limit is reached.

Both limits are checked between pieces, using the numbers your AI tool reports. A piece already running can go a
little past them, so set the limit with some room.

## Do the AI plan rules allow this?

**We found no rule that bans it, but nobody has given us a guaranteed yes.** Neither Anthropic nor OpenAI has
reviewed or approved DecompQuest, and it is not affiliated with either.

DecompQuest runs the official Claude Code or Codex tool on your PC, unmodified and signed in by you.

- **Claude:** Anthropic's [legal page](https://code.claude.com/docs/en/legal-and-compliance) says its rules do not
  "prevent an end user from signing in to the unmodified Claude Code binary with their own Claude subscription".
  The same page says developers building products "should use API key authentication", and that it does not permit
  them to offer Claude.ai login in their own apps or to route requests through people's plans. Its
  [help page](https://support.claude.com/en/articles/15036540-use-the-claude-agent-sdk-with-your-claude-plan) says
  running Claude Code from a script still draws from your plan's limits.
- **ChatGPT:** OpenAI [documents](https://developers.openai.com/codex/noninteractive) running Codex from scripts and
  scheduled jobs, and calls API keys "the right default for automation".

An API key is the clearest route with both companies. If you use a plan, its limits are yours, and either company can
restrict an account. We checked these pages on 25 December 2026. They can change.

## Is it safe to run?

- It works inside its own folder and the work folder you choose, and does not ask for administrator rights.
- The AI may edit the project's files and run one command: the check. Its web tools are switched off.
- Claude and API-key tools are kept to the work folder. Codex can change files only there, but on GameCube and Wii
  projects its own sandbox does not stop it from reading files elsewhere on your computer.
- Processor and memory use stay within the limits you set, as far as your system can enforce them.
- Updates install only if they carry the project's signature and you agree to install them.
- All of the code is public. Security problems can be reported
  [privately](https://github.com/brendongl/decompquest/blob/main/SECURITY.md).

No program is risk-free, and this one is new. If you would rather wait, that is a reasonable choice.

## Why does Windows warn me about it?

Windows shows a blue "Windows protected your PC" box for programs that few people have downloaded yet. It means "we
have not seen this file before", not "we found a virus".

A signature does not remove the warning straight away. Microsoft
[says](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/smartscreen-reputation) a new file can still
show it until enough people have installed it, which can take several weeks. Download only from our
[releases page](https://github.com/brendongl/decompquest/releases). If Windows says it found an actual threat, stop
and [tell us](https://github.com/brendongl/decompquest/issues).

## Who is behind it?

One person, [brendongl on GitHub](https://github.com/brendongl), with AI agents doing most of the programming. There
is no company and no investor. It is MIT licensed, so anyone can read, copy or change it.

It is an independent project. It is not affiliated with or endorsed by Anthropic, OpenAI, Nintendo, or any game
company.

## How do AI agents maintain it?

You report a problem. An agent writes a fix in a throwaway copy of the code. GitHub runs the tests. Two other agents
review a change to the documents, or three a change to the code, and any one of them can send it back. If they all
approve, the maintainer program merges it.

A person keeps the keys: publishing a release, signing it, and every login. Changes to the safety rules themselves
happen only when that person asks for them. See [the public record](https://brendongl.github.io/decompquest/how-its-built.html),
including the parts that are not proven yet.

## Do the game projects want this?

Some do and some do not. Many decompilation communities do not accept AI work, and that is their decision.
DecompQuest lists only projects whose own documents welcome AI help, or that already use it. If you run a project
and want it removed, [open an issue](https://github.com/brendongl/decompquest/issues) and it will be.
