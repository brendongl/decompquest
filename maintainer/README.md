# Bounded autonomous maintainer

This controller can triage routine issues, turn them into pull requests, repair its own rejected revisions and
merge documentation or routine product code. It is intentionally unable to rewrite its own authority.

## Full-auto mode

With `"full_auto": true` in the config, work from the owner's own account (their branches in this repository, their
issues, and agent branches built from those issues) is reviewed by the workers and merged without waiting for a
person, protected paths included. Failed reviews and failed CI are repaired, up to `max_repairs_per_pull` times,
and a branch that conflicts with main is merged with it and the conflict resolved.
`"scout": true` files the next bug or improvement when nothing is queued. `"engine": "codex"` runs the workers on
Codex in its own sandbox. Everyone else's issues and pull requests follow the rules below. It is off by default.
On the owner's work, findings that reviewers rate low are logged and do not block; anything higher does. After two
repairs of a pull request (`repairs_before_only_high_blocks`) only findings rated high still block it, because fresh
reviewers keep finding another medium remark and the rounds would never end. The public record then says `accepted`.
`no-auto-merge`, `agent:blocked` and `agent:failed` stop the automation on any item.

## Trust split

- Untrusted contribution code runs only on GitHub-hosted Actions runners with a read-only token and no secrets.
- Claude workers get a disposable checkout plus `Read`, `Glob` and `Grep`; issue builders additionally get
  `Edit` and `Write`. Restricted and safe modes remove shell, browser, MCP, hooks, plugins and GitHub tools.
- The controller alone owns GitHub authentication. It checks the expected login before work and again between
  review rounds and before a push or merge.
- Documentation needs the exact head SHA to pass `Required PR checks`, then two fresh structured reviews.
  Routine application, UI, scanner and catalogue code needs a third reviewer dedicated to test integrity. The
  head/base SHA, merge state and required check are re-read before a squash merge.
- Workflow, dependency, permission, auth/provider, hand-in, remote, relay, release, tools, internal GitHub,
  maintainer-policy, binary, archive, symlink, submodule, rename, test-removal and unusually large changes stop
  with `human-review-required`. This boundary prevents the automation from granting itself more authority.

The system handles at most two items per timer run, three attempts per item/revision and six Claude jobs per
UTC day. A lock prevents overlapping runs. State is atomically replaced; audit records are append-only JSONL.
A structured bug, enhancement or documentation issue may be confined-triaged into `agent:ready`; protected,
ambiguous and external-policy requests stop for a person. AI-created PRs are updated when behind and receive
one bounded confined repair pass after review findings. Any contributor may still open a normal pull request.

## Public record

The controller leaves one comment when every reviewer in a round approves and one after it merges. Rounds where a
reviewer blocks the change keep their own comment. If a change goes ahead although a reviewer asked for changes, the
round is recorded as `accepted`, never as `approved`. The second line of these comments is a hidden marker for tools:

```text
3 confined reviews ran against commit `HEAD`. Approved.
<!-- decompquest-record {"v":1,"event":"approved","pull":12,"head":"HEAD","base":"BASE","at":"TIME","reviewers":[{"role":"correctness","engine":"codex","verdict":"approve"}]} -->

3 confined reviews ran against commit `HEAD`. Accepted with open remarks.
<!-- decompquest-record {"v":1,"event":"accepted", ... and the same fields; one or more verdicts are "request_changes"} -->

Merged by the agent controller at commit `HEAD`.
<!-- decompquest-record {"v":1,"event":"merged","pull":12,"head":"HEAD","base":"BASE","at":"TIME"} -->
```

The hourly listing job is not this controller, but uses the same format for its own merges (`tools/ci/listing_merge.py`):

```text
Merged by the listing job at commit `HEAD`.
<!-- decompquest-record {"v":1,"event":"listed","pull":12,"head":"HEAD","base":"BASE","at":"TIME","rules":["judge-from-main", ...]} -->
```

Its author is `github-actions[bot]`. It is written just before the merge, so it counts only once GitHub says "merged".

Anyone can type a marker, so a reader must check all of these before counting one:

- **Author:** GitHub's API says the comment was written by the account the controller signs in with. The name inside
  a comment proves nothing. While the controller shares the owner's account, the owner could also write a marker.
- **Place:** it is line two, directly under one of the three sentences above. Other controller comments quote text that
  outsiders can influence, so a marker further down does not count.
- **Match:** `pull` is the pull request it is on. A merge counts only if GitHub says that pull request is merged and
  `head` is its last commit.

`at` is when the review round or merge finished. A comment that fails never stops a merge. It is logged and tried
again on later runs, 20 times at most, after checking on GitHub that it is not already there. If the merge command
reports an error, no merge is recorded, even if GitHub merged it. Nothing is added for changes made before this existed.

Reviewers can quote contributors, so each reason is cut to two sentences and shown as code, where GitHub makes no
mentions or links. A reason that looks like it holds a local path, address, account name, prompt or secret is left out.

## Build scripts that wait for the owner

Pull requests from `review/…` branches ask the owner whether a project's build scripts may run on users' computers. The
controller never reviews, labels, merges or closes them, and it refuses to merge any change of
`internal/projcheck/reviewed.json`, also in full-auto mode. It does two things (`script_reader.py`):

- An AI without tools reads the scripts and its advice goes between two marks in the request. Limit:
  `max_script_reads_per_day`, 10 by default, apart from `max_agent_jobs_per_day`.
- With `"notify_command": "~/bin/tell-me"` in the config, that command is started with the title and the link. Off by default.
  It runs inside this service, where the home folder is read-only.

While the controller uses the owner's login, GitHub shows a merge by either as the owner's. What keeps the controller from
approving is its own rule and test, not GitHub. A login of its own (below) closes that gap.

## Install

First authenticate `gh` and the selected CLI interactively as the intended maintainer account. Then, from a trusted
checkout of `main`:

```sh
python3 maintainer/install.py --repo OWNER/spare-cycles
systemctl --user status spare-cycles-maintainer.timer
```

The installer stores no GitHub token. It uses the existing `gh` credential and CLI login. The
user timer starts two minutes after activation and then runs about every ten minutes. To stop it:

```sh
systemctl --user disable --now spare-cycles-maintainer.timer
```

For Codex, reinstall the unit after upgrading. The controller keeps its private temporary directories and
read-only system and home mounts. It uses `systemd-run --user` and `/usr/bin/bwrap` to start each Codex CLI
in a separate filesystem with a private process namespace. Only the job directory, the CLI's own login
directory and an editing checkout are writable host mounts. The model's sandbox is narrower still.

Before reading the queue, the service tests a disposable checkout with both permission profiles. Check
`journalctl --user -u spare-cycles-maintainer.service` for `codex_preflight_ok` on the latest run. A failed
probe stops that run before any item changes. Check the reported profile, CLI installation, bubblewrap
and user namespace support before restarting the timer.

State and `audit.jsonl` live under `~/.local/state/spare-cycles-maintainer/`. Exit code 20 means authentication
is blocked; other nonzero exits are operational failures. The controller never retries inside one invocation.

## Plan: give the maintainer its own GitHub identity

_Design only, written 25 December 2026. Nothing below has been created or switched on._

Today the controller uses the owner's `gh` login. GitHub therefore shows every push, comment and merge as the
owner's, and nobody can tell from outside which of the two acted. The public record page says "not recorded" for that
reason. A separate identity fixes it, and also lets GitHub enforce limits the controller only promises today.

### Choice: a GitHub App

| | GitHub App (recommended) | Second user account |
|---|---|---|
| How it shows | `name[bot]`, marked as a bot | An ordinary user; must be described as a machine account |
| Credential | A private key that makes tokens lasting one hour | A long-lived token with a password and 2FA to look after |
| Rights | A short list, on this one repository | Collaborator role, wider than needed |
| Rules | No extra account | GitHub's terms allow one free machine account per person |

### Permissions

Repository permissions, installed on `brendongl/decompquest` only:

| Permission | Level | Used for |
|---|---|---|
| Metadata | Read | Required by GitHub |
| Contents | Read and write | Push `agent/issue-N` and repair branches, squash merge, delete the branch |
| Pull requests | Read and write | Open, update and merge |
| Issues | Read and write | Labels, comments, scout issues |
| Checks | Read | `Required PR checks` on the exact commit |
| Actions | Read | The failing log for a repair |

Leave everything else at "No access", above all **Workflows, Administration, Secrets, Environments, Pages and
Packages**. No webhook, no user sign-in, no account permissions.

Two effects to expect:

- Without Workflows, GitHub should refuse the App's pushes and merges that change `.github/workflows/`. Those then need
  the owner, also in full-auto mode. Confirm this on a test pull request.
- Contents write also covers tags and releases. GitHub has no narrower level, so close that gap with the tag rule below.

### Changes in `controller.py`, `install.py` and the tests

`github_login` has two jobs now: the account the controller must be signed in as, and the owner whose work is trusted.
Split them, or the bot would inherit the owner's trust, or the owner would lose it.

```json
{
  "repo": "brendongl/decompquest",
  "owner_login": "brendongl",
  "bot_login": "APP-SLUG[bot]",
  "bot_user_id": 0,
  "app_id": 0,
  "installation_id": 0,
  "app_key_file": "~/.config/spare-cycles-maintainer/app.pem"
}
```

1. **Token.** New `installation_token()`: sign a 9-minute JWT with `openssl dgst -sha256 -sign`, exchange it at
   `POST /app/installations/ID/access_tokens`, keep it in memory, and renew it when under 10 minutes remain. No new
   package is needed. Refuse a key file that other users can read.
2. **Where the token goes.** Only into the environment of the `gh` and `git` child processes, as `GH_TOKEN`. Never into
   the controller's own environment, a command line, the log or a worker. Git needs
   `credential.helper=!gh auth git-credential`. Set `GH_CONFIG_DIR` to an empty folder for the service, so it cannot
   fall back to the owner's login.
3. **`auth_preflight()`.** `gh api user` does not work for an App. Ask GraphQL for `viewer { login }` and compare it with
   `bot_login`. It already runs before every write and review, so it is also the place to renew the token.
4. **`owner()`** returns `owner_login`. `full_auto()` needs both logins.
5. **`owns_pull()`.** The owner's own branches: author is `owner_login`. Agent branches: author is `bot_login`, the branch
   is `agent/issue-N`, and issue N passes `owns_issue()`.
6. **`owns_issue()`.** Author is `owner_login`, or `bot_login` for issues the scout filed. `scout()` must read the titles
   of both. An issue the bot files for someone else (a problem report from the app) must **not** count as the owner's:
   give it a `from-app` label and exclude that label here, with a test.
7. **Commits.** Use `APP-SLUG[bot]` and `BOT_USER_ID+APP-SLUG[bot]@users.noreply.github.com`. The present email
   belongs to GitHub Actions and credits the wrong bot.
8. **Trace of approvals and merges.** Done, see "Public record". It looks for its own comments under the account
   `auth_preflight()` signed in as (`self.login`), so keep setting that to the bot's name as the REST API writes it.
9. **Tests:** wrong identity stops the run; bot issue without the owner's request is not trusted; an outsider's
   `agent/issue-N` branch is not trusted; the token never appears in the log or a worker's environment; an expired token
   is renewed between reviews; an approval comment comes before the merge.

Then set `maintainer_login` in `site/site.json`. The record page starts to count merges from that account. Older merges
stay "not recorded".

### Branch rules

"Protect main" today: pull request required, no approvals, `Required PR checks` on an up-to-date branch, squash only,
no force push or deletion, and nobody can bypass it. All of that applies to the App too.

With two identities, GitHub can also enforce the owner's part. At present the owner cannot approve the maintainer's pull
requests, because GitHub does not let an account approve its own.

- **Owner's approval on the few files that matter.** Turn on "Require review from Code Owners" and cut `CODEOWNERS` to:
  `/.github/`, `/maintainer/`, `/tools/ci/`, `/tools/update-sign/`, `/tools/release_config.py`, `/internal/releasemeta/`,
  `/app/update*.go`, `/SECURITY.md` and `/AGENTS.md`. The current list includes all of `/app/` and `/webui/`, which
  would stop routine merges.
- **Cost of that:** the owner's own pull requests to those files would also need an approval nobody else can give. Add
  the repository admin role as a bypass, "for pull requests only". The App is not an admin.
- **Tags:** add a tag rule for `v*` that only admins can bypass, so the App cannot start a release. Turn on immutable
  releases, so it cannot swap a published file. Updates are also protected by the offline signing key.
- The rule has "extra approval for unattributed changes" switched on. We found no public description of it. Commits by
  the App should be linked to its account; check that the first test merge is not blocked by it.

Without the Code Owners rule, full-auto mode can still merge changes to its own policy when the owner asks for them. The
website says so. Turn it on if "policy stays with a person" should be enforced and not only promised.

### What the owner has to click

1. GitHub > Settings > Developer settings > GitHub Apps > **New GitHub App**. Pick a name (it becomes the public
   `name[bot]`; "DecompQuest Maintainer" has not been checked for availability). Homepage: the project website.
   Untick **Webhook: Active**. Set the six permissions above. Choose **Only on this account**. Create.
2. On the App's page, note the **App ID**, then **Generate a private key**. A `.pem` file downloads. Move it to the
   maintainer's computer as `app_key_file` with mode 0600, and delete the download. Never put it in the repository, a
   GitHub secret or a chat.
3. **Install App** > your account > **Only select repositories** > `decompquest`. The number at the end of the page's
   address is the **installation ID**.
4. After the code change is merged: Repository > Settings > Rules > Rulesets. Edit "Protect main" and add the tag rule.
5. Settings > General > Releases: turn on immutable releases.

An agent can do the rest: the code change, the config values, the dry run and the test.

### Order, and how to go back

1. Approval comments (item 8), with the current login. Done.
2. Owner's steps 1 to 3. Merge the code change with the App switched off, which is the default without `app_id`.
3. Stop the timer, set the config, run `controller.py --dry-run`, then one documentation issue from report to merge.
   Check on GitHub that the push, comments and merge all show the bot, and that a `.github/` change is refused.
4. Apply the branch and tag rules, set `maintainer_login`, start the timer.

To go back: stop the timer, remove the App settings, start it again. If the key may have leaked, delete it on the App's
page; that ends access at once for new tokens, and suspending the installation stops the existing one.
