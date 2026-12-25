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
On the owner's work, findings that reviewers rate low are logged and do not block; anything higher does.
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
