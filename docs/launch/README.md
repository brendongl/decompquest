# Launch kit

Drafts for the first public release. **Nothing here has been posted, and nothing here is live.**

- [posts.md](posts.md): drafts for Reddit, Discord, X and Hacker News
- [where-to-post.md](where-to-post.md): where this is unwelcome, and what to check first
- [README.launch.md](README.launch.md): the README for launch day

## The switch

`mode` in `site/site.json` is the only switch. While it says `preview`, the website and README describe today's preview.

```sh
python3 tools/build_record.py --out /tmp/record.json                                       # needs GITHUB_TOKEN
python3 tools/build_site.py --record /tmp/record.json --out /tmp/site --mode launch --draft # look at the launch page
python3 tools/build_site.py --set-mode launch                                              # go live with the next merge
```

`--set-mode launch` also replaces `README.md`. It refuses while any `PLACEHOLDER` is left in the launch page, the launch
README or the FAQ. Left today: the demo recording (two places) and the Windows first-open screenshot.

## Check these claims before switching

The launch text says the following. Each one needs proof from the release that will be downloaded, not from a plan. If one
is not true on the day, change the text.

| The text says | Proof needed |
|---|---|
| Download for Windows or Linux | `releases/latest` opens the right release. It does not work while every release is marked "pre-release" |
| Works on 64-bit Windows 11 by double-click | A clean PC, no terminal, no administrator prompt |
| The demo takes about a minute, with no game, AI account or internet | Timed on that PC with the network off |
| "Answers were recorded earlier, and the demo says so" | The label is visible on the demo screen |
| Windows shows the blue box, then More info, Run anyway | Fresh download, screenshot, right publisher name |
| Finished pieces are sent to the project | Hand-in is on in this build and one piece was accepted |
| Only projects that agreed to AI help are listed | Every listed project's own words, checked that week |
| A quarter of the week is kept; CPU, memory and disk limits hold | Tried on Windows, not only Linux |
| "Install Claude Code (or Codex) and sign in there" | The setup screens really work this way |
| What the AI can see (FAQ) | Read again if the work folder or the AI tool's settings changed |
| AI plan rules (FAQ) | Open the three linked pages again on the day |
