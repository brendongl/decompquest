# Report and totals service

`service/` is one small public server with two jobs:

- **Problem reports.** The app's "Report a problem" form posts here. The service files each new problem as a GitHub
  issue and gives the reporter a page to follow: received, being worked on, fixed in version X.
- **Community counter.** Installs that opted in send counts. The website reads the totals.

It is not deployed yet, and the app has no service address until a release build sets one. Without an address the form
offers "Copy the report" and "Post on GitHub", and the counter cannot be switched on.

## Run it

```sh
docker build -f service/Dockerfile -t decompquest-service .
docker run -d --name decompquest-service --restart unless-stopped --memory 128m \
  -p 127.0.0.1:8080:8080 -v decompquest-service:/data --env-file service.env decompquest-service
```

One port (8080), one data folder (`/data`, writable by user 65532). Put it behind a reverse proxy that adds HTTPS.
`GET /healthz` answers 200 when storage works and says whether reports are being filed.

| Variable | Default | Meaning |
|---|---|---|
| `DQ_REPO` | none | `owner/name` of the repository that gets the issues |
| `DQ_GITHUB_TOKEN` | none | Token for filing. Without it, reports only wait in the queue |
| `DQ_CLIENT_IP_HEADER` | none | Header in which *your* proxy puts the visitor's address: `CF-Connecting-IP` or `X-Forwarded-For`. Leave empty without a proxy, or visitors can invent addresses |
| `DQ_ISSUES_PER_DAY` | `12` | Most new issues in 24 hours. The rest wait |
| `DQ_AGENT_PICKUP` | `0` | `1` lets the AI maintainer triage reports, as untrusted work. Read the next section first |
| `DQ_TRUSTED_LOGINS` | none | Every account the maintainer treats as the owner, separated by commas. Needed for `DQ_AGENT_PICKUP` |
| `DQ_LISTEN`, `DQ_DATA`, `DQ_PROJECTS` | set in the image | Address, data folder, project list |

**Token.** Use a fine-grained token for this one repository with *Issues: read and write* and nothing else. The other
calls (releases, comparing commits) read public data. Prefer a separate bot account.

**Before the first start**, create the label `user-report` in the repository. `no-auto-merge` and `bug` exist.

**App.** Set the address at build time: `-ldflags "-X main.serviceURL=https://reports.example.org"`. The app accepts
only HTTPS, or HTTP on this computer for tests.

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
4. Titles contain only a code, the project id and the version. The maintainer's scout reads the titles of the owner's
   issues, so a reporter's words must not be in them.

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
- `scout` must ask for `title,state,author,body,labels` and keep only the issues that pass `owns_issue`.
- `service/` belongs in `PROTECTED_PREFIXES` in `maintainer/policy.py` and `HIGH_RISK_PREFIXES` in
  `tools/ci/policy.py`. Without that, a change to this service counts as documentation.

## What is sent and kept

A report has six fields and no others: the reporter's words, app version, system type, project id, error message and a
few recognised log lines. The app accepts a field only if it has the expected form, then removes home folders, names,
emails, addresses, keys, links, install and link codes, and game file names (`internal/report`). The live activity
list is AI chat and is never used. If cleaning changes anything after the user edits the text, the app shows the
cleaned text and waits for another press of Send. The service cleans everything again.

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
