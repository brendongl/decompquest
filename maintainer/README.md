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
