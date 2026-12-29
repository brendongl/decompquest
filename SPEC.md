# DecompQuest — Spec
_Updated: 2026-11-30 · Status: public website live; Docker/Linux preview beta; hand-in and hosted relay disabled_

## Launch update (v0.2): the release we advertise
_Drafted 2026-12-25 · Status: agreed 2026-12-25, being built_

### What & why
This is the release we post about. Two promises have to be true and visible before the first post:
**(A) Easy.** Anyone who can install a game can install DecompQuest and get a verified piece of a real
game, with no terminal and nothing installed by hand. **(B) Built by AI.** The app is written, reviewed
and merged by AI agents, and anyone can check that on a public page.
Windows is the launch platform because that is where gamers are. GameCube and Wii are the launch consoles
because their tools run on Windows with no extra layer (35 projects in the catalogue, 30 unfinished).

### Must do
1. **Windows works, start to finish.** Done when: on a clean Windows 11 PC, one downloaded file opens the
   app by double-click and adds a Start-menu shortcut, with no administrator prompt, terminal, WSL or
   Docker. The app fetches every tool it needs itself (AI tool, build tools, compilers) and shows the size
   and progress. A GameCube or Wii project builds and one piece is verified at 100%. This same run passes
   automatically on a hosted Windows test machine for every release (test fixture, no retail game) and
   once by hand on a real PC with a real game. Claude and ChatGPT sign-in both work on Windows, or the one
   that does not is hidden there with an honest note.
2. **No surprise download.** Done when: the website shows exactly what the user will see on first open of the
   unsigned Windows file, and that is re-checked with a fresh download before each post.
3. **Try it in one minute.** Done when: the first screen offers "Try the demo". With no AI sign-in, no
   game file and no internet, a small original demo game has its pieces compiled and byte-checked for real
   and turning green inside 60 seconds. The AI answers in the demo are recorded and labelled as recorded.
   It ends with "Now do it for a real game".
4. **Game-first setup.** New order: demo or "Find my games" → scan (offers Dolphin's game folders when
   Dolphin is installed) → "You can help these N projects" → connect AI → one screen of recommended
   limits (one click to accept, Advanced opens today's controls) → Start. Done when: first open to a
   running shift takes at most 6 clicks and no typing with the defaults, on desktop and phone widths.
   No game found: one screen says which games work, that it must be the user's own copy, links the
   official Dolphin guide for copying a disc, and offers the demo.
5. **Only show what works.** Done when: the main list holds only projects that run on this computer,
   games found on this PC first. Everything else sits on a separate "Coming later" page. No greyed-out rows.
6. **Work lands.** Done when: hand-in is on in the public release; GitHub sign-in is asked for only at the
   first verified piece, and work is kept safely until then; each piece shows sent → accepted; and at
   least one launch project has accepted DecompQuest work before the first post.
7. **Never flood a project.** Done when: the app checks a project's open pull requests before starting a
   piece and before sending, so two users do not do the same piece; each project has a ceiling on open
   DecompQuest pull requests across all users (default 3), a batch size and a pause switch, all set by
   that project's maintainer and obeyed by every install within an hour; when the ceiling is reached the
   work waits on the user's PC and the app says why. The launch list holds only projects whose maintainer
   has agreed to receive this work.
8. **Game map and share card.** Done when: each game has a map where every square is a function, coloured
   by state, the user's own pieces marked, updating live; one click saves a picture ("I rebuilt 12 pieces
   of <game>") with no personal details, ready to post.
9. **Built by AI, in public.** Done when all four are true:
   - The maintainer works under its own bot account, so GitHub shows who did what. (Today all 25 merged
     changes show the owner's account.)
   - A "How this is built" page on the website is regenerated from GitHub automatically: changes written,
     reviewed and merged by agents, changes a person had to approve, typical time from report to fix, and
     a link to every review trail.
   - Every feature in this update starts as a public issue and goes through the agent pipeline.
   - "Report a problem" in the app shows exactly what will be sent, needs no GitHub account, and returns a
     link to follow. One real report has gone report → agent fix → reviewed merge → signed update
     installed on the Windows test machine.
10. **Community counter.** Done when: with stats switched on (opt-in, counts only), the website shows live
    totals of contributors, verified pieces and pieces accepted by projects, and the app shows the user's
    own totals. Switched off, nothing is sent.
11. **Launch kit and gate.** Done when: README and website describe this release truthfully (Windows and
    Linux, GameCube and Wii); there is a 30 to 60 second recording of the demo and of a real match; a FAQ
    covers legality, "is my game uploaded", cost and AI plan rules; a help Discord exists; and three
    non-technical testers have each gone from download to first verified piece unaided, with every place
    they got stuck fixed or filed. No post goes out before this item passes.

12. **Add your own project.** Done when: a decomp team can submit its repository on the website, most answers are read
    from the repository, the rest are asked in plain words, and a small file they commit to their own repository proves
    they agree and holds their limits. Projects that pass every automatic check are added to the list by themselves.
    A project whose build scripts are not a known template shows as "Being checked" and runs on nobody's PC until it is
    cleared, because those scripts run on every contributor's computer.

### Must never
- Send work to a project that has not agreed to receive it, or past its ceiling or pause.
- Link to, search for or download game files. Game files never leave the user's PC (unchanged).
- Publish an autonomy number the public GitHub record does not show, or hide what a person approved.
- Include game data, file paths, user names, logins or chats in a problem report, or send one without the
  user pressing Send.
- Present recorded demo answers as live AI.
- Need administrator rights, WSL, Docker or a terminal on the Windows launch path.

### Out of scope (for this update)
- macOS (needs paid Apple approval and extra tool layers). `.deb`/`.rpm` packages.
- New consoles and new decompdecomp-engine projects. Champions of Norrath (PS2) stays Linux-only.
- Matching easy pieces with no AI at all (decompdecomp's autopilot and permuter idea): next update.
- Hosted phone link; hand-in for people with no GitHub account.

### Assumptions
- The single file stays. On first run it installs itself into the user's profile (shortcut, updater).
- Hosted Windows tests use GitHub's free test machines for public repositories. No VM is needed.
- The counter and the problem-report inbox are one small public service kept in this repository.
- Releases, signing, credentials and policy stay owner-only, and the public page says so.
- The demo uses a small free compiler shipped inside the app.

### Decisions (owner, 2026-12-25: "yes for everything you recommend")
- **Where work lands:** projects whose maintainer agrees, plus DecompQuest community forks for 2 or 3 launch games.
  Four Swords Adventures is asked first. The owner's own Champions of Norrath work also waits for a yes there.
- **Windows:** the plain `.exe` download is the only one. No Microsoft Store and no paid certificate at launch, so the
  website shows honestly what Windows says on first open.
- **AI plans:** wording says the app runs the official tool, signed in by the user. API keys stand beside plans. The
  terms, the FAQ and the first-shift notice say plainly that using a Claude plan this way is a grey area and may or may
  not be allowed. The owner chose not to ask Anthropic first. Moving ChatGPT to OpenAI's plan-usage route comes later.
- **Public home:** decompquest.com; the report and counter service runs on the owner's server under it; a help Discord.
- **Bot identity:** a GitHub App for the maintainer, and a separate account or App for problem reports.

### Decisions (owner, 2026-12-25: "yes" to both open questions about submitted projects)
- **Automatic listing:** the hourly job's pull request may merge without a person whenever the fixed rules in
  `tools/ci/registry_merge.py`, taken from `main`, say it is safe: the change only stops or lowers something, or a second
  separate run wrote the same files. One switch turns it off, every such merge says in public which rules it passed,
  and anything doubtful waits for a person.
- **Unusual build scripts:** the owner approves them, one request per project, by merging it. Closing it is a no. The
  request gives facts found by fixed rules first and an AI's reading as advice after them. No automation may approve,
  whatever labels or settings say. The starting points of 2026-12-25 stay as they are.

### What 1.0 needs (the first release without "preview" in its name)

Everything public so far is a preview (the newest is v0.1.0-preview.6). The launch update becomes 1.0 when all of
these are true. Until then it ships as a beta, and says so.

1. **A real Windows 11 PC:** the downloaded `.exe` gets past the Windows warning, a real Claude or ChatGPT sign-in
   works, and a real game reaches one piece at 100%. Done by the owner, not by a test machine.
2. **Three people who are not developers** each go from download to a running shift without help.
3. **One game team has said yes**, and one piece made in the app has reached that team as a real pull request.
4. **The release path has run once for real:** a signed update from a preview to the new version, the website in
   launch mode with a real Windows screenshot, and the bot account that files problem reports.
5. **Only tried games are called workable.** Each game on the main list has been built once from an original disc,
   or carries a plain "not tried yet" mark.
6. **Seven days of beta** with outside users and no bug that loses work, leaks a file or blocks setup.

### Watch mode, the fight scene (owner's idea, 2026-12-25; built 2026-12-28)

A second way to watch a shift, next to the grid: a side-scrolling idle brawler that plays itself from what the AI
really does. Nothing is invented for show.

- **Mapping:** an enemy is a function, and bigger functions are bigger enemies. A try is a hit. A byte-for-byte
  match defeats the enemy. A function the AI gives up on runs away. A file is a stage, its biggest function the
  boss, and a folder is a world.
- **On screen:** enemies defeated, enemies left in the stage, stage and world number, and the share of the game
  rebuilt.
- **Art:** the scene uses characters and places from the player's own copy of the game, read from the imported
  disc on their computer while they watch (owner's decision, 2026-12-28; it replaces the earlier "own art only").
  The app and this repository hold only a list of file names per game (`gameart/recipes.json`), never a picture.
  Game art is shown to the owner of that DecompQuest alone: it is never saved, uploaded, put on the website, in
  share pictures or problem reports, or sent to people watching through a link. They, and games with no readable
  pictures, get our own characters, drawn for DecompQuest.
- **Rules:** the grid stays, reduced-motion settings are respected, it must cost almost no processor time, and
  the AI never sees any picture.

## What & why
Formerly Spare Cycles. The owner approved the DecompQuest name and DQ Match concept 3 on
2026-12-02. Roll out the visible name and artwork to GitHub, website, PWA, native downloads
and Docker without losing configuration, work, login state or compatibility with existing URLs.
The owner subsequently approved renaming the GitHub repository to `decompquest` and moving
the website to `/decompquest/`. Preserve repository history, issues, releases and branch protections.
Keep the legacy package URLs, data directories, environment variables, app ID,
autostart keys and module path stable in this branding-only release. No diagnostics or
submission behavior changes are included. New release downloads use the DecompQuest prefix.
Gamers who pay for Claude or ChatGPT usually have usage left at the end of the week. Spare Cycles is a free,
open-source app that spends that leftover usage on community game-decompilation projects (rebuilding classic
games' code so they can be preserved). The user downloads one file, signs in to their AI, picks games, and
watches simple progress on a web dashboard from their PC or phone. No technical knowledge needed.

## Must do
1. **One file, double-click.** Done when: a single download (Windows .exe, Linux file, Mac app) opens the
   setup wizard in an app-style window with no installer, terminal or extra software to install by hand.
2. **Connect AI.** Done when: the wizard can sign the user in to Claude (Pro/Max) or ChatGPT (Plus/Pro) by
   running the official Claude Code / Codex CLI's own sign-in in the browser (the app installs that CLI
   into its own folder if missing and never reads the login itself), OR the user pastes an API key for
   OpenRouter or another provider (Anthropic, OpenAI, Google, DeepSeek, any OpenAI-compatible URL),
   picks a model, and sets a money cap (e.g. $5/week). API keys are run through an open agent tool
   (opencode) the app installs the same way.
3. **Your computer, your limits.** Done when: the wizard scans the PC (CPU cores, RAM, free disk per
   drive), asks which folder to use, and lets the user set how much CPU % / RAM % / disk GB to dedicate
   (sensible defaults, e.g. half the cores, 25% RAM, 20 GB). The app's builds and AI tools stay inside
   those limits (OS-level limits where available), pause when the folder's drive gets nearly full, and
   the dashboard shows live use against the limits.
4. **Shift timer.** Done when: each shift can be set to 1 h, 3 h, 5 h, a custom time, or "until I pause,
   turn off the PC or run out of usage", from the wizard and the dashboard, which shows the time left.
   Optional "start automatically when the PC starts".
5. **Manual shifts, with limits.** Done when: work starts when the user presses Start, even while using
   the computer or their AI. Pause stops it. Opening/restarting the app leaves it paused, including older
   installs with a saved idle setting. Stops at the "keep for myself" reserve (default 25% of the week) and
   waits for the weekly reset when the limit message appears.
6. **Pick games.** Done when: the wizard lists projects from a public list (game, console, % rebuilt,
   "Welcomes AI"/"AI-assisted" badge, GitHub link). The list is built by a scanner that only includes repos
   whose own docs welcome AI help or that are already AI-assisted, and drops any with a no-AI policy. Discovery
   uses decomp.fun, the broader unbaked.games catalogue and GitHub search, including zero-star projects.
   Unavailable projects show the exact missing console/build/check support instead of a generic future label.
7. **Game file check.** Done when: the user drops their own copy of the game, the app checks it against
   the project's expected checksum and says "Correct version" or which version is needed.
8. **Do the work, verify it.** Done when: the AI works on one piece (function/file) at a time in its own
   copy of the project, and a piece only counts as finished when the app's own clean rebuild shows a
   100% byte match with no other piece getting worse and no forbidden tricks (new inline assembly, edits
   to build/check scripts).
9. **Dashboard (local + phone).** Done when: the dashboard at localhost shows what the AI is doing now,
   Pause/Start per shift and per game, shift time left, CPU/RAM/disk use, weekly usage used/kept (or $ spent
   for API keys), the user's % added to each game, and a
   list of pieces in plain words (ELI5 title, % matching, status: working / sent / accepted / tricky).
   It matches the approved mockups on desktop and phone.
10. **Hand in the work.** Done when: the user can choose (a) their own GitHub account (sign-in with a
   one-time code; PR from their fork) or (b) the shared Spare Cycles bot (PR credited to their nickname).
   Finished pieces are batched into one PR per project following that project's contribution rules.
11. **Online link without setup.** Done when: each install gets a link like `<site>/s/owl-7K3Q` plus a QR
   code that opens the same dashboard from anywhere, by an outbound connection from the app to a shared
   relay (no router or proxy setup). A Cloudflare quick-tunnel option works without our relay.
12. **Opt-in stats.** Done when: with the box ticked, the app sends only counts (project, pieces finished,
    % added) to the relay, which shows community totals; unticked sends nothing.
13. **Release.** Done when: a GitHub repo (MIT) builds Windows/Linux/Mac downloads and a Docker image
    (for NAS/home-server users: one `docker run` line, dashboard on a configurable port) automatically,
    and the README explains it in gamer language.
14. **Same installable web app everywhere.** Done when: the Windows, macOS, Linux and Docker builds all
    serve the approved UI at `http://localhost:<port>`; that page passes browser PWA installability checks,
    can be installed as a standalone app, and offers opt-in browser notifications for shift state changes,
    completed pieces and action-required errors. Docker and native Linux use the same UI and API behavior.
15. **Errors explain themselves.** Done when: every user-facing error says in plain gamer language what
    happened, what Spare Cycles expected, whether anything unsafe was sent or changed, and exactly what the
    user should do next. Technical details may follow the explanation, but a raw tool error, exit code or
    vague line such as "failed" or "wrong version" is never the whole message. Errors remain visible until
    dismissed and fit on both desktop and phone screens.
16. **Public explainer website.** Done when: the public project URL opens a fast, responsive one-page site
    that explains what Spare Cycles is, how the verified work loop protects games and contributors, what the
    current Docker/Linux preview can and cannot do, the roadmap, and clear links to the preview and source.
    The page uses the approved app style and a real app screenshot, works without JavaScript, and is deployed
    automatically from the reviewed public `main` branch.

## Must never
- Upload, share or commit game files or anything extracted from them.
- Submit a piece that isn't a verified 100% match, or flood a project (max 1 open PR per project per user,
  respect each project's claim/contribution rules).
- Read, copy or send the user's AI login tokens; only the official CLI handles them.
- Use the AI past the user's reserve or without an explicitly started shift; spend past an API key's money cap.
- Use more CPU, RAM or disk than the user allowed, or work outside the folder they chose.
- Send any data when stats are off; never send chats, files, names or IPs as stats.
- Touch anything outside its own app folder and chosen work folder, or need admin rights.
- Copy an AI login/token into an image, artifact, repository or app-owned data file; Docker may only use an
  explicitly mounted host login directory at runtime.
- Expose the dashboard beyond the operator's explicit port mapping, or allow a browser notification before
  the user presses an enable button.

## Out of scope (for now)
- N64/PS1/PS2/DS projects (need old Linux compilers; Windows would need WSL). v1 = GameCube/Wii projects
  built on the common decomp-toolkit template, with FSA as the first test project.
- An interactive community-statistics website (later; the relay's opt-in stats feed it).
- Live community statistics, accounts, sign-up forms and blog content on the public explainer site.
- Answering maintainer review comments automatically.

## Autonomous public maintenance

The public repository should be welcoming to both people and coding agents, while treating every issue, pull
request and patch as untrusted input. The maintainer runs continuously on the operator's machine and uses the
public GitHub repository as its live queue.

### Must do

1. **Contributor-ready repository:** issue forms, a pull-request template, contributor instructions, agent
   instructions, security policy and code ownership are visible in the public repository.
2. **Prove every proposed change:** pull requests run formatting, unit/race/vet, frontend syntax, privacy,
   secret, workflow and Docker build checks without receiving repository secrets.
3. **Protect the release branch:** `main` requires a pull request and the required checks, blocks force pushes
   and deletion, and cannot be changed by a contributor or worker agent directly.
4. **Durable autonomous intake:** a bounded systemd timer notices eligible issues and pull requests, records
   each head revision it handled, distinguishes authentication failures from code failures, and never spins.
5. **Isolated AI work and review:** builders/reviewers have access only to a disposable checkout, have no shell,
   browser, GitHub token or host-file access, and emit structured results. The controller alone talks to GitHub.
6. **Evidence-gated merge:** low-risk changes merge only after required CI and two fresh independent approvals
   of the exact head SHA, public base SHA and sanitized patch. Routine application, UI, catalogue and test
   changes require a third fresh reviewer focused on test integrity. Constitutional changes stop with a clear
   `human-review-required` label.
7. **Auditable and recoverable:** every action is written to an append-only local log and GitHub comment; failed
   work is capped and labelled rather than retried forever. Preview deployment remains separately verifiable.
8. **Autonomous issue-to-code loop:** structured public bugs, enhancements and documentation issues may be
   triaged, implemented, tested, reviewed, repaired and squash-merged without a person applying a label.
9. **Autonomous recovery:** AI-created pull requests that are behind `main` are updated automatically; review
   findings on AI-created revisions go back to a confined editor for a bounded repair attempt and fresh CI.

### Must never

- Never run contributor-controlled code on a self-hosted runner or on the maintainer host.
- Never expose AI, GitHub or application credentials to a contributor checkout or model tool.
- Never use `pull_request_target` to check out and execute a contributor branch.
- Never auto-merge changes to workflows, permissions, authentication/provider credentials, hand-in, remote
  access, releases, dependencies, maintainer automation, binary assets or the policy/security boundary itself.
- Never weaken, delete or bypass a test, rule or review to make a pull request pass.
- Never process more than two items per timer run, three attempts per revision or six AI jobs per day.

### Assumptions

- The initial controller may authenticate as the repository owner, but worker models never receive that
  credential. A dedicated GitHub App can replace the controller identity later without changing policy.
- Contributors disclose AI assistance. Both human-written and agent-written contributions use the same gates.
- Automatic merges are squash merges. The operator remains the policy and legal owner, but routine engineering
  should not require their attention.
- “Fully autonomous” means routine product engineering is unattended. The owner-only constitutional boundary
  remains intentional so the automation cannot grant itself more access or disable its own judge.

## Assumptions
- Name Spare Cycles; MIT license; Go single binary with the web UI built in.
- Wizard and dashboard are web pages; on launch the app opens them in Edge/Chrome "app mode" (window
  without browser bars), falling back to the normal browser.
- Python/ninja that projects need are fetched automatically into the app folder (via uv).
- Wizard grows to 6 steps (AI → Computer → Games → Game files → Hand-in → Done); new screens use the
  approved mockup style.
- Relay = small self-hostable server in the same repo; tested here first.
- PWA notifications are local browser notifications, not remote push: the installed page receives them while
  Spare Cycles is running. Notification permission is requested only from an explicit user action.
- Docker persists `/data`, defaults to port 6420, and receives Claude authentication through a read-only
  runtime mount for testing; credentials are never baked into the image.
- The Docker real test uses the existing FSA fixture/project, disables hand-in, and proves a genuine Claude
  attempt and verification path without creating a commit or pull request upstream.
- The public explainer is a static GitHub Pages site with no analytics, cookies, forms or third-party scripts.
- Roadmap items use honest stages rather than promised dates; the preview's disabled submission and hosted
  phone-link features remain explicit.

## Open questions
- [NEEDS ANSWER] Where the shared relay + bot live long term (domain, server, GitHub bot account and a
  GitHub OAuth app for sign-in). Until then I test on this box only.

## Agreed next stage: folder libraries, archives and updates (in progress)

### What & why
Find all selected games in folders chosen by the user, including compressed copies, and update the
installed desktop app without repeatedly visiting GitHub. Folder/archive import and signed updater
code now have local tests; production signing/publication and Windows runtime evidence remain pending.

### Must do
1. **Choose folders:** scan only explicit folders on the computer running DecompQuest, including accessible
   network shares. Show candidates, per-game matches/mismatches, progress and Cancel; retain manual file picking.
2. **Recognise contents:** identify supported disc formats by their contents and verify the exact project
   checksum, not just filenames. A wrong revision must never count as a match. Handle multiple selected games.
3. **Compressed libraries:** support a documented, tested list starting with ZIP, 7z, RAR and common tar/compression
   containers, plus supported compressed disc images. Extract only required candidates into bounded temporary
   storage; never alter originals. Clearly explain encrypted, incomplete multipart or unsupported archives.
   "All compressed formats" is a goal, not a claim until a format has passed tests.
4. **Desktop OTA:** automatically check for an update; offer Install and restart inside the app. Verify a
   signed release manifest and binary checksum, preserve settings and work, install only while paused, and
   recover to the previous executable if replacement/startup fails. No silent restart during work.
5. **Docker:** show an update notice and published image version; container replacement stays with the
   user's Docker manager. The app must not gain access to the Docker host socket.

### Must never
- Scan unrelated folders, follow links outside the chosen roots, upload game files, trust archive filenames
  as filesystem paths, run archive contents, or allow unbounded decompression/disk usage.
- Install unsigned/unverified updates, execute arbitrary download URLs, require administrator access,
  delete user data, or claim an untested platform/update path works.

### Assumptions
- Update checks are automatic; installation/restart needs one click. Current users need one more manual
  installation to receive the updater. Windows update replacement and rollback need dedicated tests.
- Scan roots refer to the app's host: a Docker user must mount the library first. Browser folder uploads
  from a different computer are a separate workflow, not silently treated as server paths.

## Changelog
- 2026-12-25: added what 1.0 needs, and the owner's watch-mode idea for after 1.0.
- 2026-12-25: drafted the launch update (v0.2): Windows-first GameCube/Wii path, one-minute demo, game-first
  setup, enabled hand-in with per-project ceilings, game map, public built-by-AI record and the launch gate.
  Compared against decompdecomp; its engine stays a separate, Linux-only project type for now.
- 2026-12-02: approved folder/archive/update scope. Add a saved 12/24-hour clock preference, newest-code-push
  catalogue ranking with unknown dates explicit, and measured ETAs where progress supports an estimate (otherwise
  state that the estimate is unavailable). Add optional Discord game presence to the future roadmap only.
  Extend console support through independently tested adapters; never enable an unsupported verifier just to
  remove a disabled row. These additions do not relax project policy, privacy or resource limits.
- 2026-12-02: owner requested manual Start/Pause instead of idle detection; keep all usage/resource limits.
  Game selection needs a permanently reachable Continue control. File-transfer completion is not verification:
  show Copying (below 100%), then elapsed Checking, then the real correct/wrong-version result.
- 2026-11-30: added the public one-page explainer: approved visual language, concrete work-loop explanation,
  honest preview limits and roadmap, no tracking or data collection, deployed from reviewed public source.
- 2026-11-30: agreed the autonomous public-maintenance control plane: contributor contract, required hosted CI,
  protected main, file-confined AI workers, two-review merge gate and explicit high-risk human exceptions.
- 2026-11-30: verified the public control plane end to end: GitHub rejected a direct push, hosted CI passed,
  two fresh confined reviewers approved one exact revision, and the durable timer squash-merged it without a
  person. Application/code changes remain deliberately human-reviewed; issue-to-PR intake still needs one live
  public smoke test after the daily worker budget resets.
- 2026-11-30: expanded the agreed target from documentation-only merging to fully autonomous routine product
  engineering, with automatic issue triage, code repair and a third test-integrity review. Credentials,
  governance, releases and security/submission controls remain owner-only.
- 2026-11-30: prepared the public Docker/Linux preview: hand-in always disabled, hosted relay off by default,
  preview-only release tags, and a fresh public history with personal paths, addresses and metadata removed.
- 2026-11-30: user-facing errors changed to persistent, phone-safe ELI5 cards: what happened, what was
  expected, and what to do next. Exact disc ID/revision mismatches are named instead of reporting missing code.
- 2026-11-29: Docker + native Linux extension built and verified: same localhost PWA, 18/18 browser
  acceptance checks on both, explicit local notifications, offline shell, cgroup-aware limits, multi-arch
  release wiring, and a genuine Docker Claude/FSA attempt that independently verified 100% with hand-in off.
- 2026-11-29: agreed overnight extension: Docker-hosted approved UI, native Linux artifact, installable
  localhost PWA and opt-in local notifications; safe Docker Claude/FSA test with no submission.
- 2026-11-29: Windows build first; Docker image added to the release list.
- 2026-11-29: added hardware scan + limits + work folder, shift timer, API-key providers (OpenRouter etc).
- 2026-11-29: created from the Discord brief, research and approved mockups.
- 2026-11-29: Bug hunt (security, correctness, portability reviews) fixed: CSRF/DNS-rebinding on local API, relay origin isolation + rate limits, verification rebuilt in an app-owned copy, agents limited to the check script, pause kills whole process tree, hand-in deletions/branch names. UI gauntlet: wizard, dashboard, modals, phone matched to mockups (6 passes, blind critics). Full scan: 38 projects, 10 supported.
- 2026-11-30: deep scan moved to decomp.fun, unbaked.games and zero-star GitHub discovery: 118 projects with clear AI permission, including 30 unfinished projects that the current retail-disc/DTK verifier can work on now. Completed games cannot be selected; every other game explains the missing support.
