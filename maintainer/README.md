# Bounded autonomous maintainer

This controller can triage routine issues, turn them into pull requests, repair its own rejected revisions and
merge documentation or routine product code. It is intentionally unable to rewrite its own authority.

## Full-auto mode

With `"full_auto": true` in the config, work from the owner's own account (their branches in this repository, their
issues, and agent branches built from those issues) is reviewed by the workers and merged without waiting for a
person, protected paths included. Failed reviews and failed CI are repaired, up to `max_repairs_per_pull` times.
`"scout": true` files the next bug or improvement when nothing is queued. `"engine": "codex"` runs the workers on
Codex in its own sandbox. Everyone else's issues and pull requests follow the rules below. It is off by default.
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

## Install

First authenticate both `gh` and Claude interactively as the intended maintainer account. Then, from a trusted
checkout of `main`:

```sh
python3 maintainer/install.py --repo OWNER/spare-cycles
systemctl --user status spare-cycles-maintainer.timer
```

The installer stores no GitHub token. It uses the existing `gh` credential and Claude subscription login. The
user timer starts two minutes after activation and then runs about every ten minutes. To stop it:

```sh
systemctl --user disable --now spare-cycles-maintainer.timer
```

State and `audit.jsonl` live under `~/.local/state/spare-cycles-maintainer/`. Exit code 20 means authentication
is blocked; other nonzero exits are operational failures. The controller never retries inside one invocation.
