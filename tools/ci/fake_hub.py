"""A small stand-in for GitHub, for tests only. It keeps what the listing and review jobs read and write."""

from __future__ import annotations

import base64
import hashlib
import http.server
import json
import re
import threading
from typing import Any
from urllib.parse import parse_qs, unquote, urlsplit

BOT = "github-actions[bot]"
REPO = "owner/quest"


class FakeHub:
    def __init__(self) -> None:
        self.main = "1" * 40
        self.pulls: dict[int, dict[str, Any]] = {}
        self.comments: list[dict[str, Any]] = []
        self.checks: dict[str, str] = {}  # commit -> conclusion, "running", or absent
        self.auto_check = "success"  # what a started check ends with
        self.check_app = "github-actions"
        self.unapproved = False  # like the real one: a newer run of the same commit waits for a person and never starts
        self.started: list[str] = []
        self.refs: dict[str, str] = {}
        self.objects: dict[str, Any] = {}
        self.files: dict[str, dict[str, str]] = {}  # commit -> path -> text
        self.commits: list[dict[str, Any]] = []  # commits that changed reviewed.json
        self.writes: list[str] = []
        self.actor = BOT
        self.refuse_merge = 0
        self.statuses: dict[str, list[dict[str, Any]]] = {}
        self.counted: set[str] = set()  # commits whose required check GitHub's merge rule has seen
        self.after_success = lambda: None
        self.before_merge = lambda: None
        self.fail: set[str] = set()  # "METHOD path-prefix" answers 500
        hub = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def serve(self) -> None:
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                split = urlsplit(self.path)
                path = split.path.removeprefix(f"/repos/{REPO}/")
                query = {key: value[0] for key, value in parse_qs(split.query).items()}
                if self.command != "GET":
                    hub.writes.append(f"{self.command} {path}")
                if any(f"{self.command} {path}".startswith(prefix) for prefix in hub.fail):
                    status, answer = 500, {}
                else:
                    status, answer = hub.answer(self.command, unquote(path), query, json.loads(body or b"null"))
                data = json.dumps(answer).encode()
                self.send_response(status)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            do_GET = do_POST = do_PATCH = do_PUT = do_DELETE = serve

            def log_message(self, *arguments: Any) -> None:
                pass

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.url = f"http://127.0.0.1:{self.server.server_port}"

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()

    def open(self, branch: str, head: str, **more: Any) -> dict[str, Any]:
        number = len(self.pulls) + 1
        pull = {"number": number, "state": "open", "merged": False, "draft": False, "user": {"login": BOT}, "labels": [], "title": "", "body": "",
                "html_url": f"https://github.com/{REPO}/pull/{number}", "base": {"ref": "main"}, "created_at": "2026-12-25T00:00:00Z", "merged_by": None, "closed_by": None,
                "head": {"ref": branch, "sha": head, "repo": {"full_name": REPO}}, **more}
        self.pulls[number] = pull
        return pull

    def said(self, number: int) -> str:
        return "\n====\n".join(c["body"] for c in self.comments if c["issue"] == number)

    def names(self, number: int) -> set[str]:
        return {label["name"] for label in self.pulls[number]["labels"]}

    def put(self, value: Any) -> str:
        sha = f"{len(self.objects) + 0xabc000:040x}"
        self.objects[sha] = value
        return sha

    def check(self, sha: str) -> dict[str, Any]:
        state = self.checks[sha]
        return {"head_sha": sha, "status": "in_progress" if state == "running" else "completed",
                "conclusion": None if state == "running" else state}

    def answer(self, method: str, path: str, query: dict[str, str], body: Any) -> tuple[int, Any]:
        def match(want: str, pattern: str) -> re.Match[str] | None:
            return re.fullmatch(pattern, path) if method == want else None
        page = int(query.get("page", 1))
        if match("GET", "git/ref/heads/main"):
            return 200, {"object": {"sha": self.main}}
        if match("GET", "pulls"):
            found = [p for p in self.pulls.values() if query.get("state") in (p["state"], "all")
                     and query.get("head") in (None, f"owner:{p['head']['ref']}")]
            return 200, found if page == 1 else []
        if match("POST", "pulls"):
            pull = self.open(body["head"], self.refs[body["head"]], title=body["title"], body=body["body"])
            return 201, pull
        if found := match("GET", r"pulls/(\d+)"):
            pull = self.pulls[int(found[1])]
            return 200, {**pull, "base": {"sha": self.main, **pull["base"]}}
        if found := match("GET", r"pulls/(\d+)/files"):
            made = self.objects.get(self.pulls[int(found[1])]["head"]["sha"])
            files = self.objects[made["tree"]]["tree"] if made else []
            return 200, [{"filename": f["path"], "sha": hashlib.sha1(b"blob %d\0" % len(t := base64.b64decode(self.objects[f["sha"]]["content"])) + t).hexdigest()} for f in files]
        if found := match("PATCH", r"pulls/(\d+)"):
            pull = self.pulls[int(found[1])]
            pull.update({key: value for key, value in body.items() if key in ("title", "body", "state")})
            if body.get("state") == "closed":
                pull["closed_by"] = {"login": self.actor}
            return 200, pull
        if found := match("PUT", r"pulls/(\d+)/merge"):
            self.before_merge()
            pull = self.pulls[int(found[1])]
            if self.refuse_merge or body["sha"] != pull["head"]["sha"]:
                return self.refuse_merge or 409, {"message": "no"}
            if body["sha"] not in self.counted:  # like the real one: a check started by hand does not count
                return 405, {"message": "Required status check \"Required PR checks\" is expected."}
            pull.update(merged=True, state="closed", merged_by={"login": self.actor})
            return 200, {"merged": True}
        if found := match("GET", r"issues/(\d+)"):
            return 200, self.pulls[int(found[1])]
        if found := match("GET", r"issues/(\d+)/comments"):
            return 200, [c for c in self.comments if c["issue"] == int(found[1])] if page == 1 else []
        if found := match("POST", r"issues/(\d+)/comments"):
            self.comments.append({"id": len(self.comments) + 1, "issue": int(found[1]), "body": body["body"], "user": {"login": BOT}})
            return 201, self.comments[-1]
        if found := match("PATCH", r"issues/comments/(\d+)"):
            self.comments[int(found[1]) - 1]["body"] = body["body"]
            return 200, {}
        if found := match("POST", r"issues/(\d+)/(labels|assignees)"):
            pull = self.pulls[int(found[1])]
            for name in body.get("labels", []):
                if name not in self.names(pull["number"]):
                    pull["labels"].append({"name": name})
            pull["assignees"] = body.get("assignees", pull.get("assignees"))
            return 200, []
        if found := match("DELETE", r"issues/(\d+)/labels/(.+)"):
            pull = self.pulls[int(found[1])]
            if found[2] not in self.names(pull["number"]):
                return 404, {}
            pull["labels"] = [label for label in pull["labels"] if label["name"] != found[2]]
            return 200, []
        if found := match("GET", r"commits/([0-9a-f]+)/check-runs"):
            sha = found[1]
            return 200, {"check_runs": [] if sha not in self.checks else [{
                **self.check(sha), "id": 1, "name": "Required PR checks", "app": {"slug": self.check_app},
                "url": f"{self.url}/repos/{REPO}/check-runs/1"}]}
        if found := match("GET", r"commits/([0-9a-f]+)/statuses"):
            return 200, self.statuses.get(found[1], [])[100 * (page - 1):100 * page]
        if found := match("POST", r"statuses/([0-9a-f]+)"):
            self.statuses.setdefault(found[1], []).insert(0, {**body, "creator": {"login": self.actor}})
            if body["context"] == "Required PR checks":
                if body["state"] == "success":
                    self.counted.add(found[1])
                    self.after_success()
                else:
                    self.counted.discard(found[1])
            return 201, {}
        if match("GET", "actions/workflows/ci.yml/runs"):
            sha = query["head_sha"]
            return 200, {"workflow_runs": ([] if sha not in self.checks else [{
                **self.check(sha), "id": list(self.checks).index(sha) + 1, "run_attempt": 1}]) + ([{
                "head_sha": sha, "status": "completed", "conclusion": "action_required", "id": 999, "run_attempt": 1}]
                if self.unapproved else [])}
        if found := match("GET", r"actions/runs/(\d+)/attempts/(\d+)/jobs"):
            run = int(found[1])
            if not 1 <= run <= len(self.checks) or found[2] != "1":
                return 200, {"jobs": []}
            return 200, {"jobs": [{**self.check(list(self.checks)[run - 1]), "name": "Required PR checks",
                                   "check_run_url": f"{self.url}/repos/{REPO}/check-runs/1"}]}
        if match("POST", "actions/workflows/ci.yml/dispatches"):
            self.started.append(body["ref"])
            for pull in self.pulls.values():
                if pull["state"] == "open" and pull["head"]["ref"] == body["ref"]:
                    self.checks[pull["head"]["sha"]] = self.auto_check
            return 204, {}
        # Only what a review request needs to write one file on a branch of its own.
        if match("POST", "git/blobs") or match("POST", "git/trees") or match("POST", "git/commits"):
            return 201, {"sha": self.put(body)}
        if found := match("GET", r"git/commits/([0-9a-f]+)"):
            made = self.objects.get(found[1])
            return 200, {"sha": found[1], "tree": {"sha": made["tree"] if made else "7" * 40},
                         "parents": [{"sha": sha} for sha in made["parents"]] if made else []}
        if match("POST", "git/refs"):
            name = body["ref"].removeprefix("refs/heads/")
            if name in self.refs:
                return 422, {}
            self.refs[name] = body["sha"]
            return 201, {}
        if found := match("PATCH", r"git/refs/heads/(.+)"):
            self.refs[found[1]] = body["sha"]
            for pull in self.pulls.values():
                if pull["state"] == "open" and pull["head"]["ref"] == found[1]:
                    pull["head"]["sha"] = body["sha"]
            return 200, {}
        if found := match("DELETE", r"git/refs/heads/(.+)"):
            return (204, {}) if self.refs.pop(found[1], None) else (422, {})
        if match("GET", "commits"):
            return 200, self.commits
        if found := match("GET", r"commits/([0-9a-f]+)/pulls"):
            return 200, [p for p in self.pulls.values() if p.get("merge_commit_sha") == found[1]]
        return 404, {"message": f"not in the stand-in: {method} {path}"}
