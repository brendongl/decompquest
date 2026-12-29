"""The few GitHub calls the listing and review jobs need. Standard library only; tests replace the address."""

from __future__ import annotations

import json
import os
import time
import urllib.error
import urllib.parse
import urllib.request
from typing import Any

BOT = "github-actions[bot]"  # who the workflow's own token acts as
REQUIRED_CHECK = "Required PR checks"
LISTING_SUCCESS = "Passed for this commit in the checks the listing job started"
REQUEST_SUCCESS = "Passed for this commit in the checks the review request job started"
STOP = "no-auto-merge"
PERSON = "human-review-required"


class HubError(RuntimeError):
    def __init__(self, text: str, status: int = 0):
        super().__init__(text)
        self.status = status


class Hub:
    def __init__(self, repo: str, token: str, api: str = ""):
        self.repo, self.token = repo, token
        self.api = api or os.environ.get("GITHUB_API_URL", "https://api.github.com")

    def call(self, method: str, path: str, body: Any = None) -> Any:
        request = urllib.request.Request(
            f"{self.api}/repos/{self.repo}/{path}", method=method,
            data=None if body is None else json.dumps(body).encode(),
            headers={"Authorization": f"Bearer {self.token}", "Accept": "application/vnd.github+json",
                     "Content-Type": "application/json", "User-Agent": "DecompQuest"})
        try:
            with urllib.request.urlopen(request, timeout=60) as response:
                text = response.read()
        except urllib.error.HTTPError as error:
            raise HubError(f"GitHub answered {error.code} to {method} {path.split('?')[0]}", error.code) from error
        except (urllib.error.URLError, TimeoutError) as error:
            raise HubError(f"GitHub could not be reached for {method} {path.split('?')[0]}") from error
        return json.loads(text) if text else None

    def get(self, path: str) -> Any:
        return self.call("GET", path)

    def pages(self, path: str, most: int = 10) -> list[dict[str, Any]]:
        """Every entry, or an error. A list that was cut short must never look complete."""
        found: list[dict[str, Any]] = []
        for page in range(1, most + 1):
            part = self.get(f"{path}{'&' if '?' in path else '?'}per_page=100&page={page}")
            found += part
            if len(part) < 100:
                return found
        raise HubError(f"too many entries in {path.split('?')[0]}")

    def main(self) -> str:
        return self.get("git/ref/heads/main")["object"]["sha"]

    def pull_for(self, branch: str) -> dict[str, Any] | None:
        owner = self.repo.split("/")[0]
        found = self.get(f"pulls?state=open&base=main&head={urllib.parse.quote(owner)}:{urllib.parse.quote(branch)}")
        return self.get(f"pulls/{found[0]['number']}") if found else None

    def add_labels(self, number: int, *names: str) -> None:
        self.call("POST", f"issues/{number}/labels", {"labels": list(names)})

    def drop_label(self, number: int, name: str) -> None:
        try:
            self.call("DELETE", f"issues/{number}/labels/{urllib.parse.quote(name)}")
        except HubError as error:
            if error.status != 404:
                raise

    def say(self, number: int, marker: str, body: str) -> int:
        """One comment per marker: written once, then kept up to date."""
        text = f"{body}\n\n{marker}\n"
        for comment in self.pages(f"issues/{number}/comments"):
            if comment["user"]["login"] == BOT and str(comment["body"]).rstrip().endswith(marker):
                if comment["body"].strip() != text.strip():
                    self.call("PATCH", f"issues/comments/{comment['id']}", {"body": text})
                return comment["id"]
        return self.call("POST", f"issues/{number}/comments", {"body": text})["id"]

    # The checks have to be started by hand: GitHub starts no workflow for what a workflow's own token pushed.
    def ci_runs(self, sha: str) -> list[dict[str, Any]]:
        # GitHub also lists a run of its own that waits for a person's approval. That one never ran and says nothing.
        return [run for run in self.get(f"actions/workflows/ci.yml/runs?head_sha={sha}&per_page=100")["workflow_runs"]
                if run["conclusion"] != "action_required"]

    def check_state(self, sha: str) -> str:
        """"passed", "failed", "running" or "missing". Only GitHub Actions' own result counts, and only the newest."""
        # The aggregate job may not exist yet while its prerequisites are running.
        workflows = self.ci_runs(sha)
        if not workflows:
            return "missing"
        latest = max(workflows, key=lambda run: (run["id"], run["run_attempt"]))
        if latest["head_sha"] != sha:
            return "missing"
        if latest["status"] != "completed":
            return "running"
        if latest["conclusion"] != "success":
            return "failed"
        runs = [run for run in self.get(f"commits/{sha}/check-runs?per_page=100")["check_runs"]
                if run["name"] == REQUIRED_CHECK and (run.get("app") or {}).get("slug") == "github-actions"]
        if not runs:
            return "missing"
        newest = max(runs, key=lambda run: run["id"])
        if newest["head_sha"] != sha or not newest.get("url"):
            return "missing"
        if newest["status"] != "completed":
            return "running"
        if newest["conclusion"] != "success":
            return "failed"
        # A rerun keeps the run ID. Only accept the check linked from this attempt's job.
        jobs = self.get(f"actions/runs/{latest['id']}/attempts/{latest['run_attempt']}/jobs?per_page=100")["jobs"]
        for job in jobs:
            if job["name"] == REQUIRED_CHECK and job["head_sha"] == sha and job["check_run_url"] == newest["url"]:
                if job["status"] != "completed":
                    return "running"
                return "passed" if job["conclusion"] == "success" else "failed"
        return "missing"

    def start_checks(self, branch: str, sha: str) -> None:
        """Start them unless this exact commit already has a run."""
        if not self.ci_runs(sha):
            self.call("POST", "actions/workflows/ci.yml/dispatches", {"ref": branch})

    def count_checks(self, sha: str, why: str = LISTING_SUCCESS) -> None:
        """Tell GitHub's merge rule that the required check passed. It does not count checks a workflow was started for
        by hand, so the merge would be refused. Call this only after check_state said "passed" for this commit."""
        self.call("POST", f"statuses/{sha}", {"state": "success", "context": REQUIRED_CHECK,
                                              "description": why})

    def counted(self, sha: str) -> bool:
        """The merge rule already has a success from this job. Statuses are newest first."""
        for status in self.pages(f"commits/{sha}/statuses"):
            if status["context"] == REQUIRED_CHECK:
                return status["state"] == "success" and (status.get("creator") or {}).get("login") == BOT
        return False

    def withdraw_checks(self, sha: str) -> None:
        self.call("POST", f"statuses/{sha}", {"state": "error", "context": REQUIRED_CHECK,
                                              "description": "Listing merge stopped. Fresh verification is required."})

    def clear_stale_success(self, sha: str) -> None:
        """Recover if an earlier run stopped after posting success. Statuses are newest first."""
        for status in self.pages(f"commits/{sha}/statuses"):
            if status["context"] == REQUIRED_CHECK:
                if (status["state"] == "success" and status["description"] == LISTING_SUCCESS
                        and (status.get("creator") or {}).get("login") == BOT):
                    self.withdraw_checks(sha)
                break

    def wait_for_checks(self, sha: str, minutes: float, pause: float = 20) -> str:
        end = time.monotonic() + minutes * 60
        while True:
            state = self.check_state(sha)
            if state in ("passed", "failed") or time.monotonic() >= end:
                return state
            time.sleep(pause)
