# Spare Cycles bugs

## 2026-12-31: After Quit, the open window only said "Connection lost"
- **Symptom:** Reported by the owner on Windows. The program had been closed while its window was open. The window kept a dashboard with a working-looking Start button, and pressing it advised checking the network.
- **Cause:** Confirmed: Quit ended the program but not its separate browser window, and every failed request was described as a network fault.
- **Fix:** Quit closes the window on Windows. A page that gets no answer for 8 seconds says that DecompQuest is closed and how to open it, without the dead buttons, and comes back by itself. A phone is told to check the computer instead.
- **Guard:** `tools/pwa_test.py` closes the connection under an open page and restores it.

## 2026-12-31: The home screen showed a six-day-old usage number, and Start trusted it
- **Symptom:** Found on a real Windows PC with ChatGPT: the share of the week shown was ten points too low, with the wrong day for the new week. After a break, Start could also run a first piece past the limit the user had set.
- **Cause:** Confirmed: the reading was only renewed after a piece or with a button deep in Settings; its age was only visible under "More numbers".
- **Fix:** With ChatGPT, `freshenUsage` reads the account again when the number is over an hour old: when the page is open, and before a shift decides to work. This uses none of the plan. A failed check is tried again after 15 minutes. For Claude, which only reports while it works, a number older than a day says how old it is, and a number from a finished week is no longer shown.
- **Guard:** `TestOldUsageIsReadAgainBeforeWorkIsAllowed`, and the old-reading check in `tools/setup_test.py`.

## 2026-12-31: Bright white scroll bars on Windows
- **Symptom:** Found on the same PC: the page and the demo's code box had white scroll bars on the dark screen.
- **Cause:** Confirmed: the page never told the browser that it is dark. Linux and phone browsers hide their scroll bars, so earlier screenshots looked right.
- **Fix:** `color-scheme: dark` for the app and the website.

## 2026-12-31: The app never opened while a network drive did not answer
- **Symptom:** Start-up hung for ever, with no window and no message, on a computer with a mounted network drive that had stopped answering. Older builds did the same.
- **Cause:** Confirmed with a system-call trace: before it opens its port, `scanHardware` asked every folder under `/mnt`, `/media` and `/Volumes` for its free space, one after another; the call for a silent network drive never returns.
- **Fix:** `driveSpaces` asks all drives side by side and waits at most 1.5 seconds; a silent drive is left out and is not asked again while the old question still waits. With four dead drives still mounted the app opens in 1.9 seconds.
- **Guard:** `TestDriveSpacesSkipsASilentDrive`.

## 2026-12-31: A new player could not tell what the app was doing, or what to press
- **Symptom:** Found by AI testers playing a first-time, non-technical user, a strict editor and random-press robots. Typing fast in "Search games" scrambled the letters. An API key was saved half-typed. After Pause and Start the dashboard kept saying "Paused by you". The picture said "Start a shift" while the shift was on, and a piece kept "AI working now" while paused. With its only game stopped, the main button offered Pause. The folder list took 7 seconds when a network drive was asleep. "Sign in" gave no answer for a second and a half. The browser's or phone's Back button left the app. Opened explanations folded themselves after 3 seconds. After setup there was no way to change the AI. Opening the API key choice, or starting a ChatGPT sign-in, and leaving again switched the AI anyway, so the next Start had no AI that worked. A sign-in that was given up kept watching, and later pushed the player off the "Change AI" page. Someone who had accepted the notice with ChatGPT and then changed to Claude never saw the Claude account warning. Adding a game switched a paused one back on. With "Change" pressed, the setup page scrolled back up by itself. Changing the API service kept the old service's model name, which the new one does not know. A long game name pushed the phone page sideways. "Coming later" listed games that already work.
- **Cause:** Confirmed: a field's own handler redrew the page before the new text was stored; removing a focused field fires its change event; the last idle reason outlived the pause; the pill, picture and main button each looked at different state; drives were checked one after another without a time limit; the choice was saved before the key or sign-in was there; saving the list of games marked every game as on; a redraw gave the last button its focus back, which scrolls to it; `W.aiBusy` was read but never set; the setup screens never used the browser history.
- **Fix:** Store typed text first (capture phase) and drop the change handler of a field that is being redrawn. One reading of the state for title, picture, pill and button. Check folders side by side for at most 1.5 seconds. The AI only changes once the new one is ready. A game that is already in the list keeps its own switch. Real history entries for steps and pop-ups. "Change" next to "Your AI" in Settings. Each API service brings its own model names. Setup now asks one question per screen, in plain words; the account-risk notice stays in bold above the choice it belongs to, and there is an early hint before signing in.
- **Verified:** `tools/setup_test.py` covers each of these at computer and phone width; `TestExistingFoldersSkipsAnUnreachableDrive` covers the hanging drive. Go tests, race tests and vet pass, as do the demo, PWA and hand-in page tests. First open to a running shift is still 6 clicks without typing.
- **Watch for:** AI testers are not people; a real newcomer has not tried it yet. Sign-in and AI work were faked in these runs, so the waiting time before the first piece was not judged. `tools/handin_test.py` needs a build with `-ldflags "-X main.handInBuild=true"`; on a normal build it stops at the first check.

## 2026-12-03: Console entries lacked project-specific build/check adapters
- **Symptom:** PS2, Xbox and N64 entries displayed generic missing-support messages.
- **Cause:** Confirmed: the worker assumed the GameCube/Wii decomp-toolkit layout, input and build commands. Some Xbox entries were actually Xbox 360. A Gex parent repository's link to an AI-assisted fork was incorrectly treated as its own contribution permission.
- **Fix:** Add compiled, pinned experimental adapters for Stretch Panic USA (PS2) and the explicitly AI-assisted Teraunce Gex64 fork (N64), on Linux x86-64. Add bounded PS2 ISO/executable import and N64 byte-order normalization, preserving exact original hashes and independent whole-output checks. Reject assembly-placeholder credit, protected edits and missing/refused current AI permission. Preserve executable compiler permissions. Keep other games disabled with project-specific reasons rather than inventing working SDKs/verifiers. Display experimental status and update file selection hints.
- **Verified:** Unit/race tests and vet pass. Both actual pinned compiler toolchains execute synthetic positive/negative comparisons in isolated Docker; PS2 loaded-image checking rejects changed bytes, and N64 linking/conversion work. Cross-compilation is not native Windows/ARM64 runtime proof. Full retail-input workflows remain **missing evidence**, so this is a partial console expansion, not complete console support.
- **Watch for:** Proprietary Xbox SDKs, unmatched original inputs and project-specific full-build gaps remain blockers. See `docs/console-adapters.md`. No upstream game work was submitted.

## 2026-12-03: Reviewed-source download could exceed storage or lose its prior copy
- **Symptom:** New regression tests exhausted the disk allowance after the file-list request or forced a manifest-write failure; the download still installed or had already replaced its previous source.
- **Cause:** Confirmed: the allowance was checked only once, and source replacement preceded manifest installation without rollback.
- **Fix:** Recheck the budget under the import-copy lock for every exact-length blob and the manifest; stage both; install them as a rollback-capable pair. Preserve recovery backups if rollback itself fails. Check pinned Git hashes and never request excluded research assets.
- **Verified:** Both regressions failed before and pass after. Race tests also cover short/excess/empty content, interrupted transfer, invalid metadata and rollback after base replacement. No real user source folder was touched by tests.
- **Watch for:** Abrupt process/power loss is not a filesystem transaction; retained recovery backups are not automatically discarded on rollback failure.

## 2026-12-03: Settings did not show the selected work folder
- **Symptom:** The folder chosen during setup could not be found in Settings.
- **Cause:** Confirmed: the wizard saved `workDir`, but `settingsModal()` omitted it entirely.
- **Fix:** Show the full, selectable work-folder path in a labelled read-only field. Explain that it belongs to the computer running the app and is inside the container for Docker. Do not change paths or migrate files implicitly. Refresh the PWA shell cache.
- **Verified:** The browser regression fails before the fix at the missing-field assertion and passes on the rebuilt real app at desktop and phone widths. It checks exact saved path, selection, wrapping/escaping of long paths, and unchanged persisted `workDir` after saving other settings. PWA acceptance checks pass; no production configuration or real game files were used.
- **Watch for:** This adds visibility, not folder relocation. Windows-native runtime and release deployment are separate verification gates.

## 2026-12-03: An expired older release blocked a valid update
- **Symptom:** A client that skipped a release could not discover a newer valid signed update if an intermediate manifest had expired.
- **Cause:** Confirmed by a failing isolated regression: discovery returned immediately on an unusable candidate, including after finding a valid higher sequence.
- **Fix:** Continue checking the bounded release list, retain the highest independently verified unexpired candidate, and report rejection errors when no usable update exists. Signature, expiry, sequence and official-location checks remain mandatory for each candidate.
- **Verified:** Original reproduction and app normal/race tests pass. Ten cases cover expired, unsigned, mismatched-version, foreign-location and unavailable candidates in both list orders. Rejected files are never installed.
- **Watch for:** Actual Windows replacement is still unverified; this test covers discovery and does not establish Windows runtime support.

## 2026-12-03: Fresh Docker owners were sent past setup
- **Symptom:** A new Docker install opened the dashboard instead of the setup wizard, even with its correct private link.
- **Cause:** Confirmed: the UI tested `!isRemote` instead of the server's `canConfigure` permission. Docker port forwarding makes the connection a network peer; keyed owners still have configuration permission.
- **Fix:** Use `canConfigure` to enter initial setup. Keep anonymous viewers out, preserve the server's authorization checks, and refresh the offline shell cache. Add fresh-install Docker coverage to hosted CI.
- **Verified:** The new isolated-container Playwright test fails against the previous image at the keyed-owner setup assertion. With the fix, both desktop and phone widths pass initial setup, provider-screen navigation and cookie-preserving reload; anonymous configuration remains forbidden. No login, AI request or real game data is used.
- **Watch for:** Tests that start with `setupDone=true` or force the wizard cannot verify first-run routing.

## 2026-12-03: A network client could impersonate localhost
- **Symptom:** A separate disposable container without the control key received `canControl=true` and `canConfigure=true` by supplying a loopback Host header.
- **Cause:** Confirmed in the running image: authorization classified requests by a client-controlled Host value without checking the connection peer when listening on the network.
- **Fix:** Network-bound listeners require an actual loopback socket peer for implicit local trust; other callers require the private key, even through a Docker published localhost port. Forwarded headers never establish local trust. Empty configured keys fail closed. Native loopback-only listeners retain their desktop behavior.
- **Verified:** Added a regression covering network/IPv6/malformed peers, positive keyed control and empty-key failure; it failed before the fix and passes afterward with the full race suite. A separate container repeating the original request now receives `canControl=false`, `canConfigure=false`. The rebuilt image also passes all 24 desktop/phone browser checks with explicit keyed access.
- **Watch for:** Docker owners must open the keyed link printed in their container log; a keyless localhost browser is view-only. Do not weaken the boundary to accommodate an untrusted reverse proxy.

## 2026-12-03: Zero settings silently disabled spending/storage caps
- **Symptom:** Saving `moneyCap: 0` or `diskGB: 0` returned success and disabled the corresponding limit; malformed numeric types also reported success without applying the requested setting.
- **Cause:** Confirmed via the previous Docker image and failing regression tests: only CPU/RAM/reserve were clamped, while worker/import guards interpreted non-positive caps as unlimited. JSON decode failures during config merge were silently discarded.
- **Fix:** Validate patch types and positive finite money caps, bound disk limits, cap the settings request size, and fail closed before/during API work when a persisted spending cap is invalid. Reject bad patches without changing settings.
- **Verified:** Original tests fail on the previous behavior, then pass with the fix; complete Go race suite and vet pass. Rebuilt Docker rejects zero/negative/null caps and malformed types without changing configuration; all 23 negative-path checks pass.
- **Watch for:** This prevents disabling the spending gate; it does not make third-party billing or delayed usage accounting a guaranteed real-time spending cutoff.

## 2026-12-03: Docker hid update failures and overstated resource limits
- **Symptom:** Check for updates returned only Docker-manager instructions even when signing was unconfigured or the check failed. An unlimited container claimed a hard CPU/RAM cap was enforced.
- **Cause:** Confirmed in the running previous image: `updateStatus` overwrote every result in Docker; `limitMethod` assumed the container environment implied configured runtime caps. Inspect showed zero Docker memory/CPU quotas while the UI claimed enforcement.
- **Fix:** Preserve check outcomes and configuration errors, append Docker-specific installation guidance, and replace desktop restart instructions only when an update exists. Explain that hard caps must be configured in Docker and the in-app setting controls build jobs. Add public key/sequence build arguments for keyed container release builds.
- **Verified:** Both regression tests failed before the fixes and pass afterward. Rebuilt Docker with a public key and deliberately blocked update network reports the actual connection failure plus Docker guidance. No-cap container no longer claims an enforced cap. Runtime binary hash matches the rebuilt image.
- **Watch for:** No Docker socket or authority to change host limits is added. OS/manager limits and Windows runtime remain separate evidence.

## 2026-12-02: Imports, retries and update preparation
- **Symptom:** Requested multi-game folder import, useful progress after repeated near-matches, measured build times, and in-app updates.
- **Cause:** Confirmed: imports reused extraction paths, a cancelled/bad replacement could lose an existing copy, partial source was discarded, and no signed updater existed. Review also reproduced stale cached disk usage allowing sequential imports past the configured allowance.
- **Fix:** Private staging with rollback, exact-hash checks, bounded archive readers, cancellable imports/tool downloads, explicit confined folder scans and recent mismatch details. Fresh storage accounting replaces cached import allowances. Keep independently checked partial drafts separate from accepted work; invalidate drafts when the baseline changes. Explicit retry never starts a shift or bypasses limits. Build stages use their own previous successful duration. Added signed update discovery, staging and separate-process restart/rollback with a local signing tool.
- **Verified:** ⚠️ Go race tests, synthetic import/archive/confinement/cancellation/rollback tests, desktop/mobile browser checks, Docker browser24 and PWA19 checks, and Windows cross-compilation pass. Linux real-app update/restart and failed-start rollback preserve configuration. No real game contents used in these tests. Production signing and actual Windows replacement remain missing evidence.
- **Watch for:** 7z requires installed 7-Zip (included in Docker); Linux native and packaged decoder fixtures pass. Encrypted/multipart/nested archives remain unsupported. Network-filesystem stalls and external extractor disk enforcement are not hard OS-level guarantees. New-console adapters must retain their verification gate; no unsupported games were enabled.

## 2026-12-02: Oversized sign-in output could block updates
- **Cause:** Scanner stopped at its line limit without closing the pipe or stopping the child; sign-in and its update activity reference could remain active indefinitely.
- **Fix:** Bound line and retained-output sizes, close the reader, stop the child on scan failure, and retain the activity reference only until the child exits.
- **Verified:** A fake CLI emits an oversized line and waits; race-tested regression proves sign-in exits with an error and releases the update gate. No live account or credentials used.

## 2026-12-02: Ambiguous paused pieces, repeated first-build text and invisible model defaults
- **Symptom:** "Tricky, paused" while a shift continues, first-build text after completed attempts, unclear models and account usage.
- **Cause:** Confirmed in code and owner screenshots: one generic `tricky` badge covered all unsuccessful attempts; `workOnce` repeats a hard-coded first-build label; provider commands omitted model flags; account quota was scaled against the reserve and labeled as game-only usage. Provider-process errors were not checked before candidate verification.
- **Fix:** Distinguish no-match, set-aside and interrupted attempts; name the recurring clean-build stage. Add saved model selectors and an explained Auto heuristic, pass explicit CLI model flags and record the requested model per piece. Stop verification on provider error. Label weekly quota as account-wide, last reported, with observation time and unknown states; do not recycle old rollout files as new readings.
- **Verified:** Partial until Windows runtime testing. Local Go and browser evidence is recorded in the conversation checkpoint. No guarantee of quota savings or model access; live account polling and additional quota windows remain unfinished.

## 2026-12-02: Setup navigation, misleading file progress and idle-gated Start
- **Symptom:** Continue required scrolling through the entire game list; "Checking 100%" looked frozen; Start waited for 30 idle minutes.
- **Cause:** Confirmed: navigation followed the full catalogue; upload-byte progress was displayed as verification progress (`webui/static/app.js`); `canWork` and `stopReason` used activity detection (`app/worker.go`).
- **Fix:** Fixed-position game navigation; Copying capped below100 then explicit elapsed Checking until the real result. Manual Start/Pause with scheduler wake, no activity detector, legacy idle settings ignored. App restarts paused; launch-at-login opens only the app. Usage, money and disk gates retained.
- **Verified:** ⚠️ Linux Chromium900/390px regression checks pass; original preview3 fails the same Continue visibility test. Delayed checking-state transport fixture plus real synthetic invalid-DOL rejection pass. Go unit/race/vet and PWA19 pass. Windows executable still requires actual Windows testing; no real Sonic Heroes disc was used for this regression.
- **Watch for:** Folder scanning, archive decompression, OTA and automatic diagnostics are not part of this fix. Do not equate bytes copied with completed version verification.

## 2026-11-30: Errors were short, technical, and easy to misunderstand
- **Symptom:** "we need the spare cycle app to be verbose but eli5 about errors"; for example, a wrong disc could say only "No game code found on that disc."
- **Cause:** Backend errors were passed straight to small pills or browser alerts, often using raw tool/operating-system text with no explanation or next step (`app/trees.go`, `app/api.go`, `webui/static/app.js`). Confirmed by auditing every user-visible error path.
- **Fix:** Game checks now return a plain title plus a full explanation; the UI uses readable error cards and a persistent action-error banner. Upload, sign-in, setup-tool, work-loop and phone-link failures now say what happened, what remains safe, and what to do next.
- **Verified:** ✅ The rebuilt live Docker app returned the full Rev 1-required/Rev 0-found explanation after uploading the exact 1.4 GB ISO. Playwright proved the complete error card fits at 720 px and 390 px without clipping, and the general action-error banner stays visible with a next step. Docker E2E passes 24/24, PWA E2E 18/18, and Go race tests/vet plus JavaScript checks pass.
- **Watch for:** Keep raw technical details only after the plain explanation; never replace the useful next step with a tool exit code.

## 2026-11-30: Valid Gauntlet disc was reported as missing game code
- **Symptom:** A Gauntlet: Dark Legacy disc image was rejected with the vague message "No game code found on that disc."
- **Cause:** The scanner preferred the project's generated `build.sha1` over the retail input hash in `config.yml`, and disc validation deleted its extraction before deciding whether `main.dol` existed (`scanner/main.go`, `app/trees.go`). Confirmed against the source project and the supplied image. That image is `GUNE5D Rev 0`; the project requires `GUNE5D Rev 1`.
- **Fix:** Prefer the retail config hash, retain/disclose required revision metadata, report the actual disc ID/revision before cleanup, and advance the PWA shell cache so installed phones receive the corrected UI.
- **Verified:** ✅ The rebuilt live Docker container accepted the full 1.4 GB upload and returned `Needs the USA Rev 1 (GUNE5D); this disc is GUNE5D Rev 0`; the live browser labels the project `GameCube · USA Rev 1`. Docker E2E passes 24/24, PWA E2E 18/18, and Go race tests/vet plus JS/Python syntax checks pass.
- **Watch for:** A Rev 0 image is genuinely the wrong revision and must remain rejected; the corrected message must ask for Rev 1 rather than accepting it.

## 2026-11-30: Paused shift still shows time remaining
- **Symptom:** The phone dashboard says "Off shift" while also showing "Shift time left 0h 29m."
- **Cause:** `stopShift` switches `ShiftActive` off without clearing `State.ShiftEnd`, and the timer endpoint starts a deadline even when the shift is inactive (`app/worker.go`, `app/api.go`). Confirmed in the real Docker API and E2E screenshot.
- **Fix:** Clear the deadline on stop, apply a new deadline only to an active shift, and suppress inactive countdowns in serialized state.
- **Verified:** ✅ Unit/race tests pass; rebuilt Docker E2E proves Start → Pause leaves `active=false`, an empty `timeLeft`, and no countdown on the phone screenshot.
- **Watch for:** A chosen duration must remain saved for the next shift even though the inactive countdown is cleared.

## 2026-11-30: Controlled LAN phone hides Settings
- **Symptom:** A phone opening the Docker dashboard with the correct control key can start and pause shifts, but has no Settings button.
- **Cause:** The UI hides Settings whenever `isRemote` is true (`webui/static/app.js`), while the backend intentionally permits local-only operations for a keyed direct-LAN request when Docker listens on all interfaces (`app/api.go`). Confirmed by the Docker Playwright E2E: `canControl=true`, but `canConfigure` was absent and no gear rendered.
- **Fix:** Exposed one backend `canConfigure` decision and use it consistently for local-only routes and Settings/Add-game visibility.
- **Verified:** ✅ Unit test keeps anonymous LAN and keyed internet requests blocked; rebuilt Docker E2E proves a keyed direct-LAN phone can open Settings while an unkeyed viewer remains view-only.
- **Watch for:** Relay/tunnel viewers must remain unable to configure the machine even when they have the control key.

## 2026-11-30: Docker dashboard unreachable from phone
- **Symptom:** the running Docker dashboard works at `127.0.0.1:16420`, but the example LAN address `192.0.2.10:16420` refuses the connection.
- **Cause:** The container was published as `127.0.0.1:16420:6420`, so Docker listens only on loopback, confirmed by `ss` and a failed LAN-IP curl. This is a deployment binding issue, not an application crash.
- **Fix:** Recreated the verified container with `0.0.0.0:16420→6420`, restart policy `unless-stopped`, and the same persistent `/data`; the link-key control gate remains enabled.
- **Verified:** ⚠️ Server-side verified: LAN HTTP 200, keyed phone-sized browser gets control + Settings, anonymous browser is view-only, and restart persistence passes. Actual phone confirmation is still needed.
- **Watch for:** A direct LAN `http://` URL can display/control the dashboard, but browser PWA installation and notifications require a secure context; those remain available on `http://localhost` or a future HTTPS phone link.
## 2026-12-02: Two attempts permanently excluded a function
- **Cause:** persisted attempt counters permanently filtered targets at two sessions; UI implied inherited match percentages were our progress.
- **Fix:** six-hour cooldown instead of permanent exclusion, show starting percentage and session count; provider errors pause immediately and three consecutive empty sessions pause to protect quota. Explicit Start resets the empty-session guard.
- **Verified:** Go race/unit tests cover cooldown expiry, interruption exceptions and the empty-session guard. Desktop/mobile browser tests cover cooldown labels, baseline copy and removal of the fixed two-try text.
- **Remaining:** partial source recovery and real-provider retry testing are not implemented/proven by this change. A cooldown does not guarantee a solution.

## 2026-12-28: Shift stopped itself although the AI was working
- **Symptom:** Four Swords Adventures paused after three "The AI didn't change anything" pieces. Two of the answers said the workspace was read-only.
- **Cause:** (1) Codex tells its model that the sandbox is read-only. That is true for Codex itself, but the app's own edit tools do write, and some sessions gave up. (2) `pickTargets` preferred functions at 99.97%, where one constant's place is left and nobody has found a fix. (3) An honest "no change helps" counted as an empty session.
- **Fix:** The prompt says the edit tools work; functions at 99.9% or more wait for easier ones; a session that tested its work no longer counts as empty.
- **Verified:** Unit and race tests. Live result: see the pull request.
- **Watch for:** A session with no checks at all still counts, so a broken sign-in still pauses after three.

## 2026-12-29: The page kept showing the previous version after an update
- **Symptom:** After updating the app, the browser still showed the old page, without the fight scene. A second visit was needed.
- **Cause:** `webui/static/sw.js` answered page files from its saved copy first, so the first visit after an update always ran the old version. The app also sent no `Cache-Control`, so a proxy in front could keep old files.
- **Fix:** The running app is asked first and the saved copy is only used when it cannot be reached. When a new version replaces an old one, open pages load again by themselves. Page files are sent with `private, no-cache`.
- **Verified:** Firefox and Chromium with a saved profile, going from two older versions to this one: one visit shows the new page, and the saved copy still opens offline. `tools/pwa_test.py` passes; a unit test covers the header.
- **Watch for:** Bump `CACHE` in `sw.js` whenever page files change, or open pages will not load again by themselves.

## 2026-12-30: A new version of a game's build scripts would not start without its Python packages
- **Symptom:** Found while reviewing the new Four Swords Adventures scripts, before anyone was affected: they stop at once with "libclang 18.1.1 is required, found: not installed".
- **Cause:** That project now checks for exact Python packages on start. The app's own Python only held the build runner.
- **Fix:** The app carries the exact versions this project needs and installs them once into its own Python, ready-made packages only. They are not read from the project, so a project cannot make the app install something (#70 tried that and needed far more code to stay safe).
- **Verified:** See the pull request.
- **Watch for:** When the project moves to other versions, its scripts stop with the same message. Update `projectPackages` in `app/adapters.go` before approving those scripts.

## 2027-01-01: The AI was told how close it was, but not what was still wrong
- **Symptom:** Reported by a reader of the code: on GameCube and Wii games the check only answered with a percentage or the compiler's errors, so the AI had to guess which instructions differ.
- **Cause:** The check returned the number from the project's report. The PS2 path already listed the differing instructions, this one never did.
- **Fix:** After each build the app disassembles the game's object file and the new one with the same tool, lines them up and adds the instructions that differ to the answer (at most 160 lines). A check before the first edit works too. Names and labels the tools make up are not counted as differences. Accepting a function still depends only on the rebuild and the byte check.
- **Verified:** On 11,547 compiled functions of one real project: all 645 partly matched ones get an answer, and of 10,902 finished ones 1 is wrongly called different (an assembly label with two names).
- **Watch for:** It is only a hint. Where the object files or the disassembler are missing, the answer is the percentage alone, as before.
