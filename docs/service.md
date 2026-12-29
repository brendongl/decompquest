# Report and totals service

`service/` is one small public server with three jobs:

- **Problem reports.** The app's "Report a problem" form posts here. The service files each new problem as a GitHub
  issue and gives the reporter a page to follow: received, being worked on, fixed in version X.
- **Community counter.** Installs that opted in send counts. The website reads the totals.

- **Submitted projects.** The page `add.html` asks here what a repository says about itself, and sends in its name.

It runs at `https://api.decompquest.com`. The app has no service address until a release build sets one. Without an address the form
offers "Copy the report" and "Post on GitHub", and the counter cannot be switched on.

## Run it

The plan is the owner's server behind Cloudflare Tunnel. **The address is `https://api.decompquest.com`.**

```sh
install -m 600 service/service.env.example ~/decompquest-service.env   # then fill it in
DQ_ENV_FILE=~/decompquest-service.env docker compose -f service/compose.yml up -d --build
curl http://127.0.0.1:16480/healthz
```

In the tunnel, send the public name `api.decompquest.com` to `http://127.0.0.1:16480`. (If `cloudflared` runs in a
container, it needs the host's network for that address.) `service/compose.yml` allows 128 MB of memory, half a
processor and one port on this computer only, and keeps `/data` in a Docker volume. Do not put a login page in front:
the app, the website and reporters must reach it.

- App: `-X main.serviceURL=https://api.decompquest.com`
- Website totals: `https://api.decompquest.com/v1/totals`
- A reporter's page: `https://api.decompquest.com/r/<code>`

`GET /healthz` answers 200 when storage works and says whether reports are being filed.

| Variable | Default | Meaning |
|---|---|---|
| `DQ_REPO` | none | `owner/name` of the repository that gets the issues |
| `DQ_GITHUB_TOKEN` | none | Token for filing. Without it, reports only wait in the queue |
| `DQ_CLIENT_IP_HEADER` | none | Header in which *your* proxy puts the visitor's address: `CF-Connecting-IP` for Cloudflare Tunnel, `X-Forwarded-For` for others (the last value counts). Leave empty without a proxy, or visitors can invent addresses |
| `DQ_ISSUES_PER_DAY` | `12` | Most new issues in 24 hours. The rest wait |
| `DQ_AGENT_PICKUP` | `0` | `1` lets the AI maintainer triage reports, as untrusted work. Read the next section first |
| `DQ_TRUSTED_LOGINS` | none | Every account the maintainer treats as the owner, separated by commas. Needed for `DQ_AGENT_PICKUP` |
| `DQ_LISTEN`, `DQ_DATA`, `DQ_PROJECTS` | set in the image | Address, data folder, project list |
| `DQ_SITE` | `https://decompquest.com` | The only website whose pages may use the project endpoints |
| `DQ_READ_TOKEN` | none | Optional token without any permission, only for reading public repositories. Without it GitHub allows 60 requests an hour, enough for about 20 new projects; then the page says so and people fill in the file by hand |

## Submitted projects

`GET /v1/projects/check?repo=owner/name` looks at one public GitHub repository and keeps the answer for an hour. It takes
a name or a github.com address and opens `api.github.com`, `raw.githubusercontent.com` and `decomp.dev`, nothing
else. `202` means "still reading, ask again". `POST /v1/projects {"repo": "owner/name"}` remembers a name.
`GET /v1/projects/status/owner/name` and the page `/p/owner/name` say how it is doing.

Limits: 20 new looks an hour and 5 submissions a day per visitor, 60 of each for everybody together. A name
whose team file never appears is forgotten after 30 days.

The service decides nothing. `GET /v1/projects` lists names whose repository holds a `decompquest.json`. The hourly job
(`scanner -submissions`, `.github/workflows/submissions.yml`) takes the names, reads every fact again itself and writes
`registry/submissions.json`. The service shows that published decision on the status page.

### Listing, step by step

`internal/projcheck/decide.go` holds the rules in one place; the same input always gives the same answer.

- `registry/submissions.json`: every submitted project, its state, the reason, and the approved commit.
- `internal/projcheck/reviewed.json`: the approvals. The owner gives them by merging a review request, see "When build
  scripts wait for the owner". To do it by hand instead, open a pull request the owner merges: to approve a project's own build scripts, read them at the
  commit you saw, then add `{"repo", "scripts", "by", "at", "note"}` with the `scripts` value from its submission. That
  approves these scripts, not later ones. Settings in `configure.py` may keep changing.
- `internal/projcheck/buildcheck/known.json`: hashes of every published decomp-toolkit template version. After a new
  template release run `python3 -I internal/projcheck/buildcheck/buildcheck.py --learn <checkout of the template>`.

### Checked commits

Building a project runs its own Python on somebody's computer. So for every project, submitted or found by our own
search, people build one exact commit. `registry/pins.json` holds that commit and a hash of the build scripts in it,
never the scripts. The same commit is the project's `pin` in both project lists. An app that finds no pin, or whose
copy did not come from one, does not run the project.

The hourly job looks at the newest commit of every project:

- Same scripts: the pin moves there. Ordinary progress needs nobody.
- Other scripts: the pin stays. `held` says why, `look` where to start reading, `waiting` is the hash to put into
  `reviewed.json` once somebody read them. The next run then moves the pin.
- Another game file, checksum, folder name, main branch, or a settings file that reaches outside the project: the pin
  stays too, and `reviewed.json` does not release it. The entry in the project list has to be corrected by hand.

`how` says what the trust rests on: `template` (all public template files, unchanged), `review` (a person read them) or
`starting point, not read by a person`. The last one is what it says: on 25 December 2026 the scripts were taken as they
were, so that they cannot change unnoticed from then on. Only `go run ./scanner -submissions <names> -starting-points`
writes such entries, and only a person should run that. A new project from the weekly search has no pin and stays
unavailable until its scripts pass the template check or are reviewed.

"Scripts" means every file that is not source code, a document or a setting, also tools the build never starts. That
is on purpose: a build script can start any of them. The price is that a team that often edits its tools is held often.
Hashing only the files the build seems to reach was measured on 25 December 2026 and would hardly help: of 9 projects whose
scripts changed within a week, 8 had also changed files the build can reach; of 7 that changed within a day, 6 had.

If the job's pull requests are not merged (automatic merging off, or a person is needed), pins stand still. People can go on working, but their pieces are then made
for older code, and files the team changed since are skipped.

The N64 and PS2 projects (`internal/recipes`) and Champions of Norrath (`app/decompdecomp.go`) have no pin in this file.
The first two are tied to one commit inside the app. The program that works on Norrath is tied to one commit too, and
the project's repository is only read as data.

### The listing merges by itself

`.github/workflows/submissions.yml` runs every hour. Two separate machines read all projects, without any right to
write. A third takes the files of the first, opens or refreshes the pull request `automation/submitted-projects`, starts its
checks and runs `tools/ci/listing_merge.py`. That merges the pull request only if all of this is true:

- The variable `AUTO_LISTING` is `on`, and the pull request has no label `no-auto-merge`.
- The job itself opened it, it sits on the newest `main`, and exactly the job's five files changed.
- `tools/ci/registry_merge.py` says it is safe. Either the change only stops things (a pause, a lower limit, a withdrawn
  agreement), or the second machine wrote the same files. In both cases only submitted projects changed, except that
  any pin may move while its scripts are the same, reviewed or the template's, and no new starting point appears; both project
  lists are equal; people can only build a commit that is approved by the template check, by `reviewed.json` or by an
  unchanged earlier approval; every agreement links to the project's own `decompquest.json`; limits are in range; no id
  changed; at most 5 projects are new and 25 changed.
- `Required PR checks` passed for exactly this commit. The job starts that check itself, and GitHub's merge rule does not
  count checks started that way, so the job then reports the passed result as a commit status of the same name.
- All of the above still holds a moment before the merge, and the public comment with the passed rules is posted.

Both scripts come from `main`, never from the pull request, whose files are only read. If anything is missing or
doubtful, the pull request stays open and one comment on it says why. `human-review-required` marks those that need a
person; the others are tried again an hour later. The comment on a merge has the format in `maintainer/README.md`,
"Public record", with the event `listed`.

**To turn it off:** repository Settings > Secrets and variables > Actions > Variables, set `AUTO_LISTING` to anything but
`on`, or delete it. Each run reads it again. The job then only says whether the rules would allow the merge. A run that
has already started keeps the old value; put `no-auto-merge` on the pull request to stop that one too.

### When build scripts wait for the owner

A new project with scripts of its own, or a checked commit held because the scripts changed, needs a person. For each,
the same workflow opens one pull request that adds one approval to `internal/projcheck/reviewed.json`
(`tools/ci/review_requests.py`).

- **Merging it is a yes, closing it is a no.** After a no, the same scripts are never asked about again; other scripts are
  a new question. To take a no back, reopen the request. Waiting costs nothing: people keep building the last approved
  version, or the project stays under "Coming later".
- **The button works once the checks passed.** The job starts `Required PR checks` for the request, waits, and reports the
  passed result as a commit status, as the listing job does. Every change of `main` makes the request wait for the next
  hourly run, which brings it up to date and reports again.
- **Only the owner's own merge counts.** No job merges these. The listing job accepts only its five files, the maintainer
  refuses any change of `reviewed.json` in every mode, and before each listing `check-approvals` asks GitHub who merged
  the last changes of that file. If it was not the owner, the listing stops with an error.
- **What it says:** what the project is, what changed, then facts found by fixed rules (`tools/ci/script_facts.py`):
  addresses, programs, places outside the project's folder, ways to run hidden code, text aimed at a reader, unreadable
  files, and finished programs in the repository. What is new since the approved version comes first. The rules find
  the usual ways and can be got round by code written to hide, and the request says that too.
- **The AI's reading** comes last and is marked as advice. It runs on the maintainer's computer
  (`maintainer/script_reader.py`), because the signed-in AI account is there; a job in a public repository would need a paid
  key as a secret. The AI has no tools, files or network and gets the scripts as marked data. Its answer can only
  replace the text between two marks. Without an AI the request is complete anyway.
- **At most five are open**, the longest waiting first. If a project's scripts change again, a new request takes the
  old one's place. The approval names the commit that was read, so a yes helps although newer scripts already wait.
- **Not asked about:** the starting points, finished games, projects marked as not workable, and holds that an approval
  cannot lift (another checksum, folder, main branch, or settings that reach outside).

**A note to the owner.** The request is assigned to the owner, so GitHub's own app can notify. For anything else, set
`notify_command` in `~/.config/spare-cycles-maintainer/config.json`: one command, started without a shell, that gets
the title and the link as its last two arguments. Off when not set. Each project sends at most one note a day.
`max_script_reads_per_day` (10) limits the AI.

## A report is never the owner's own work

In full-auto mode the maintainer builds and merges issues written by the owner's account, protected files included.
It recognises the owner by the issue's author. If the service's token belongs to that account, every stranger's report
would look like the owner's order. The service prevents this by itself:

1. Every issue is created with the label `no-auto-merge` in the same call. The maintainer skips such issues, whoever
   wrote them, so nothing happens until a person acts.
2. The service checks GitHub's answer. If the labels are missing it closes the issue at once and stops filing until
   it is restarted. `/healthz` shows this.
3. `no-auto-merge` is left out only if `DQ_AGENT_PICKUP=1` **and** GitHub confirms that the token's account is not in
   `DQ_TRUSTED_LOGINS`. The author of each created issue is checked again. Such a report goes the normal way for
   strangers: confined triage, routine files only, three reviews.
4. Titles are "App report" and a code the service makes. The maintainer's scout reads the titles of the owner's
   issues, so nothing the sender chose may be in them, not even the version or project.

**What this does not cover.** With the owner's token, a person who removes `no-auto-merge` from a report turns it into
owner work. The same happens to older bot reports if the maintainer later moves to the bot's account. Until the change
below is in, do not remove that label from a report: write a new issue in your own words instead, and never give
the service and the maintainer the same account.

### Proposed change to the maintainer (not applied)

The maintainer should recognise a report by its content, not only by its author. In `maintainer/controller.py`:

```diff
+    @staticmethod
+    def relayed(issue: dict[str, Any]) -> bool:
+        """A stranger's report that the report service filed, whichever account its token belongs to."""
+        if "body" not in issue or "labels" not in issue:
+            return True  # not enough information to call it the owner's own words
+        labels = {label["name"] for label in issue["labels"] or []}
+        return "user-report" in labels or "decompquest-app-report" in str(issue["body"] or "")
+
     def owns_issue(self, issue: dict[str, Any]) -> bool:
-        return self.full_auto() and (issue.get("author") or {}).get("login") == self.owner()
+        return (self.full_auto() and (issue.get("author") or {}).get("login") == self.owner()
+                and not self.relayed(issue))
```

- `owns_pull` must ask for `author,body,labels` instead of `author`.
- `scout` must leave these issues out. The smallest change that does this alone:

  ```diff
  -                                "--json", "title,state"])
  +                                "--json", "title,state,labels"])
  +        history = [{"title": i["title"], "state": i["state"]} for i in history
  +                   if "user-report" not in {label["name"] for label in i.get("labels", [])}]
  ```

- `service/` belongs in `PROTECTED_PREFIXES` in `maintainer/policy.py` and `HIGH_RISK_PREFIXES` in
  `tools/ci/policy.py`. Without that, a change to this service counts as documentation.

## What is sent and kept

A report has six fields and no others: the reporter's words, app version, system type, project id, error message and a
few recognised log lines. The app accepts a field only if it has the expected form, then removes home folders, names,
emails, addresses, keys, links, install and link codes, game file names and GitHub names other than the owners of
listed projects (`internal/report`). The live activity list is AI chat and is never used. If cleaning changes anything after the user edits the text, the app shows the
cleaned text and waits for another press of Send. The service cleans everything again.

If the answer to Send gets lost, the app says that it does not know whether the report arrived. The same report sent
again from the same address on the same day gets the same link and is not counted twice.

A counter message is `{"id": …, "projects": {"<project>": {"verified": 12, "accepted": 3, "percent": 0.4}}}`. The id is
a random number made when the user opts in and used for nothing else. The service stores only its hash.

The data folder holds three append-only files. A report's text is dropped once it is on GitHub, and the files are
rewritten every day, so dropped text is really gone. Reports that could not be filed are deleted after 90 days.

## Threats

**Reports that try to steer the AI maintainer.** Assume every report is written by an attacker. Besides the section
above: the text sits in a code box longer than any run of backticks in it, so it cannot close the box, mention people
or close issues. A warning stands above it. Hidden and direction-changing characters are removed. What remains is
an agent being talked into a bad but routine change; the confined triage, file limits and reviews are there for that.

**Flooding.** 16 KB per request, exact fields, 5 reports an hour and 10 a day per address, 120 an hour from everyone,
1,000 waiting, 12 new issues a day. The same error becomes one issue with a count. Links other than plain github.com
ones are removed, so there is nothing to gain from spam. Web pages cannot post here. An attacker with many addresses can still
fill the inbox for a while; the app then offers copy and GitHub. An attacker can also be first to report a real
error with nonsense words. Later reports then only raise the count, until the issue is closed and 14 days have passed since
that first report.

**Cheating the counter.** The numbers are what installs say, not proof. Only listed projects count, accepted can never
exceed verified, a new id starts with at most 500 pieces and gains at most 200 a day, and one address can add three
ids a day. Someone determined can still inflate the totals. Call them "shared by users" on the website, and take
"accepted" from GitHub where it matters.

**Privacy.** Addresses are used only as a keyed hash in memory. The key changes daily and is never saved. Nothing about
visitors is logged; check that your proxy does not log them either. No cleaner is perfect, and issues are public:
that is why people see the whole report first. If something slips through, delete the issue on GitHub.

**A stolen token** can only write issues in one repository.

## Endpoints

| Request | Answer |
|---|---|
| `POST /v1/reports` | `201 {"id", "path"}` |
| `GET /v1/reports/{id}` | State as JSON |
| `GET /r/{id}` | The reporter's page |
| `POST /v1/counts` | The new totals |
| `GET /v1/totals` | `{"contributors", "verified", "accepted", "games": {…}, "updated"}`, cached for 5 minutes, readable from any website |
| `GET /healthz` | Health |

"Fixed in version X" appears only when GitHub shows that the release contains the fixing commit. If the commit is
not known, the page says the fix comes with the next update.
