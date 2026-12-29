# Sending finished work

DecompQuest sends a piece to a game project only when all of these are true. If any one is missing, the piece
stays on the user's computer and the dashboard says why.

1. The app was built for it (see "The build switch").
2. The project's maintainer agreed, in public, to receive DecompQuest work.
3. The project is not paused and has a free place.
4. The user signed in to GitHub and said yes for that game, seeing the project and the account name.
5. The project's rules and open pull requests could be checked just now. If they cannot, the app waits.

## Project rules: `registry/launch.json`

One line per project. The app reads the file from this repository's `main` branch at most once an hour.

| Field | Meaning |
| --- | --- |
| `id`, `repo` | Must match the project list. Rules for another repository are ignored |
| `consent` | `none` or `agreed` |
| `consentUrl` | Required with `agreed`: a page of the project's own GitHub repository where the maintainer said yes |
| `maxOpen` | Open DecompQuest pull requests for all users together, 0 to 10. Default 3 |
| `batch` | Pieces per pull request, 1 to 50. Default 3 |
| `paused`, `pauseReason` | Stops sending. The reason is shown to users |
| `rules` | Up to 10 short wishes, shown to users as plain text |
| `branchPrefix` | Optional first part of branch names, such as `unit/`. A pull request about one file is then named after it: `unit/JSystem__JAudio__JASHeapCtrl-x7k2mp` |
| `targetBranch`, `pullTitle` | Optional. Where pull requests go, and their title with `{file}` and `{count}` |
| `doNotTouch` | Optional. Up to 30 files, folders or patterns. No AI is given work there, and changes there are never sent |
| `aiConditions`, `contact`, `progressUrl` | Optional. For people. The first is shown before sending |
| `extraCheck` | Optional. A command the team wants run first. It is never run, and nothing is sent until a person adds it to the app |
| `claimTitle` | Optional. Title of the claim issue, with `{file}`. For a later version |
| `claimIssue` | Optional. `true` means the team wants an issue opened for each file first. The app cannot do that yet, so it does not send there |

Each project's line is accepted whole or not at all: an unknown field or a value out of range stops sending to that
project and to no other. If the file as a whole cannot be read, the app keeps the last good copy. Rules can stop or limit sending. They cannot choose where work goes, run anything, or say yes
for a user. A user's yes is stored in their own data folder (`handin.json`) with the project and account it was
given for. If either changes, they are asked again.

When `consentUrl` is the team's own `decompquest.json`, the app reads that file again before sending, at most an hour
old, and it wins over this one. If it is gone or broken, nothing is sent. See [the team file](team-file.md).

Never set `agreed` without the link. To stop everything for one project, set `paused` to `true` on `main`.

## Limits

- One open DecompQuest pull request per user and project. The next batch waits until the team decides.
- Every pull request comes from a branch starting with `decompquest/` (or the team's `branchPrefix`) and its description ends with
  `<!-- decompquest-handin:v1 -->`. Either one makes it count toward `maxOpen`.
- Source files covered by any open pull request, or named in somebody else's open issue (`claim: game/act_ganon.cpp`),
  are skipped before a piece starts and again right before it is sent. If either list cannot be read completely,
  nothing is sent.
- If GitHub clearly refuses a pull request, its branch is removed and the app tries again a day later.
- After opening a pull request the app looks again. If two computers sent at the same moment and there is no
  room for both, or both touched the same file, the higher pull request number closes itself and its pieces wait.
- After a decision, or when the team changed a file we also changed, waiting pieces are rebuilt on the project's
  newest code during the next shift, whichever game is on. Only pieces that still match are sent. A piece that no
  longer fits goes back to be worked on, with those built on it; the others stay. A build problem on the computer
  itself decides nothing.
- "Newest" means the newest commit whose build scripts are checked (`docs/service.md`, "Checked commits"). It can be a
  little behind the team. If a waiting piece does not fit it and the team has changed the same file since, nothing is
  given up: the pieces stay and the check is repeated when the checked commit has moved. Pull requests always go to the
  team's current branch, and a file that changed there is never overwritten.
- A copy from an app version without checked commits is replaced before anything is built. If it holds finished work and
  is newer than the checked commit, it stays untouched until the checked commit has caught up. Finished pieces can still
  be sent in the meantime, because sending needs no build.
- Work saved by versions before this queue is split by source file. Such pieces that share a file or a changed
  header can only go together, so they wait if there are more of them than `batch`.
- A closed pull request is watched for 14 days. If the team added the work themselves, it counts as accepted.
  Otherwise the same piece is never sent again.

## The build switch

`main.handInBuild` is `false` in the source, so plain builds and Docker images never send anything.
`tools/package_release.py` sets it to `true` for release downloads. `--disable-hand-in` or
`SPARECYCLES_DISABLE_HANDIN=1` turns sending off in any build.

GitHub sign-in needs the public client ID of a GitHub OAuth app with device flow enabled, in
`release/github-client-id.txt`. Without it, the app says that sign-in is not set up and keeps the work.

## Tests

`go test ./app` runs the whole path against a local stand-in for GitHub. `tools/handin_test.py` checks the
question and the waiting states in a browser. Neither contacts GitHub.
