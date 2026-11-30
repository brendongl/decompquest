# Contributing to Spare Cycles

Thank you for helping. Human-written and AI-assisted contributions are welcome under the same rules: be
transparent, keep changes focused, and prove what changed.

## Before you start

- Search existing issues and pull requests.
- For behavior changes, open or claim an issue first. Small documentation and test fixes may go straight to a
  pull request.
- Never upload game images, extracted game data, API keys, login files, personal paths, private network details
  or generated build output.
- Read `AGENTS.md`. It applies to people using coding agents as well as agents operating directly on a checkout.
- Respect the upstream project's contribution and AI policy. Spare Cycles does not override it.

## Build and check

Go 1.22+, Docker and Node.js are used by the complete check. No npm dependencies are required.

```sh
gofmt -w app scanner relay internal webui
go test ./...
go test -race ./...
go vet ./...
node --check webui/static/app.js
docker build -t sparecycles:contributor-check .
```

Run the tests relevant to your change locally. GitHub runs the complete fork-safe suite on every pull request.
Do not edit a test merely to hide a regression. If a test is wrong, explain why and replace it with a stronger
one in the same pull request.

## Pull requests

- Keep one purpose per pull request.
- Explain the user-visible problem, the cause, the change and the evidence.
- Disclose AI assistance and name the harness/model when known.
- Do not claim upstream project work as your own.
- Do not add generated binaries or vendored credentials.
- Maintainer automation may triage routine issues, implement them, request or repair changes, add tests and
  squash-merge documentation or routine product code after its independent gates pass.
- Add `no-auto-merge` if you want a maintainer to merge your pull request manually.

Changes to workflows, permissions, authentication, hand-in, remote access, releases, dependencies, maintainer
automation, binary assets or security boundaries always require explicit maintainer review.

The automation's exact trust boundaries and limits are documented in `maintainer/README.md`. A clear issue
created with the bug, feature or documentation form may be confined-triaged into `agent:ready` automatically.
Ambiguous, external-policy and protected-scope requests stop for a person.

## Issues

Use the issue forms. Include a minimal reproduction and plain-language expected result. Logs must be redacted;
never include tokens or copyrighted game data. Project add/remove requests should link to the upstream project's
current contribution and AI policy.

## Security reports

Do not open a public issue for a vulnerability or exposed credential. Follow `SECURITY.md` and use GitHub's
private vulnerability reporting form.
