# DecompQuest — Spec
_Updated: 2026-11-30 · Status: public website live; Docker/Linux preview beta; hand-in and hosted relay disabled_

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
