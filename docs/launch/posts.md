# Post drafts

**Drafts only. Nothing has been posted.** An AI wrote these. Before posting, put them in your own words and take out
anything that is not true on the day. Read [where-to-post.md](where-to-post.md) first and use the checks in
[README.md](README.md).

Keep these in every version: AI does the work, AI built the app, you need your own copy of the game, and it is not
affiliated with Anthropic or OpenAI. Do not write "use your leftover Claude" or "powered by ChatGPT", and do not use
their logos.

## Reddit: a community about AI coding tools

**Title:** I made a free app that puts leftover AI time into rebuilding old GameCube games

> Most weeks I had AI time left over, so I built something for it to do.
>
> There are open projects that rewrite the code of old games until it compiles to exactly the same bytes as the original.
> That makes it a good job for an AI, because there is nothing to argue about: the bytes match or they don't.
>
> DecompQuest gives your AI one function at a time, rebuilds the game on your PC and throws the attempt away unless it is
> an exact match. Matches go to the project as a pull request that says AI helped.
>
> It runs the official Claude Code or Codex tool on your PC, signed in by you, or an API key with a weekly limit. It keeps
> 25% of your week for you by default. It only lists projects that welcome AI work. You need your own copy of the game.
>
> There is a one-minute demo that needs no game and no AI account. The AI's answers in the demo are recorded, but the
> building and checking are real.
>
> AI agents also wrote most of the app. There is a page that shows which changes they made, which ones I had to approve,
> and where the record has gaps: [link]
>
> Windows and Linux, GameCube and Wii for now. Free, MIT licensed. Not affiliated with Anthropic or OpenAI, and the FAQ
> covers what their plan rules say.
>
> What I'd like to know: where did you get stuck?

## Reddit: GameCube or Wii fans

Ask the moderators first.

**Title:** A free app that lets your PC help rebuild the source code of GameCube games (uses AI, so skip it if that's not your thing)

> Some fans are rebuilding the source code of GameCube and Wii games, function by function, until it matches the original
> exactly. It helps people understand and preserve them.
>
> I made an app that lets an AI on your PC help with that. Up front: the code is written by AI, and so was most of the app.
> Many of these projects don't want AI work, so it only lists the ones that do.
>
> You need your own copy of a listed game, and it stays on your PC. The AI does see parts of the game's code, and the FAQ
> says exactly which parts.
>
> You can try the demo without a game or an AI account. It takes about a minute: [link]
>
> It does not make a PC port and it does not come with any games.

## Discord: a server that said yes

> Hi, I made a free app called DecompQuest. It has your AI work on open GameCube and Wii decompilation projects, one
> function at a time, and only keeps exact matches. Windows and Linux.
>
> It only works with projects that said yes to AI help, and each hand-in says it was AI-assisted. There's a one-minute demo
> that needs no game or AI account: [link]
>
> It's new, so things will break. Tell me where you got stuck and I'll fix it.

## Message to a project's maintainer, before any public post

> Hi, I run DecompQuest, a free app that lets people's AI work on matching functions. I'd like to ask before anyone sends
> you anything.
>
> Would you want this for [project]? If yes, you decide how many open pull requests there can be, how many functions go in
> each, and you can pause it whenever you like. Each one is an exact match, checked on the sender's PC, and says it was
> AI-assisted.
>
> If the answer is no, that's fine, and I'll make sure it isn't listed.

## X

> I made a free app that puts leftover AI time to work on old games.
>
> Your AI rewrites one small piece of a GameCube game's code. Your PC checks every byte. Only exact matches count.
>
> One-minute demo, no game or AI account needed: [link]

Second post in the thread:

> AI agents also wrote most of the app. This page shows what they did, what I had to approve and what nobody recorded: [link]
>
> You need your own copy of the game. Only projects that welcome AI help are listed. Not affiliated with Anthropic or OpenAI.

With it: the demo recording.

## Show HN

**Do not paste this.** Hacker News does not allow generated or AI-edited text, in posts or replies. Use the facts and write
it yourself, in one sitting, the way you would tell a friend. Shorter than this is fine.

**Title idea:** Show HN: DecompQuest – AI matches GameCube functions, your PC checks every byte

Facts worth using:

- Why you made it, and what you tried first that did not work.
- One function at a time. Rebuilt from a clean copy, compared byte for byte. The AI cannot mark its own work.
- Go, one file, Windows and Linux. Runs the official Claude Code or Codex tool, or an API key.
- The demo needs no account. Its AI answers are recorded.
- AI agents wrote most of the app. The record page shows the gaps too: at first, approvals and merges left no separate trace,
  because the agents shared your GitHub account.
- What is weak: many functions never match, only two consoles, Windows shows a warning.

Questions to expect, so have your own answer ready:

- Is this legal?
- Many decompilation projects don't want AI code. Why build this?
- Does it break the rules of AI subscriptions?
- Does an exact match mean the code is any good? (No. It proves the behaviour is the same, not that it reads well.)
- If AI wrote it, why should I run it on my PC?
