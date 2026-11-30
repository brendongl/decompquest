#!/usr/bin/env python3
"""Bounded controller for reviewing PRs and turning approved issues into PRs.

Contributor code is never executed here. Deterministic tests run only on GitHub-hosted runners.
"""

from __future__ import annotations

import argparse
import datetime as dt
import fcntl
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Any

if __package__:
    from . import agent
    from .policy import classify
else:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    import agent
    from policy import classify


class ControllerError(RuntimeError):
    pass


class AuthError(ControllerError):
    pass


def utcnow() -> str:
    return dt.datetime.now(dt.timezone.utc).isoformat()


class Controller:
    def __init__(self, config: dict[str, Any], *, dry_run: bool = False):
        self.config = config
        self.repo = str(config["repo"])
        self.state_dir = Path(config["state_dir"]).expanduser()
        self.state_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
        self.state_path = self.state_dir / "state.json"
        self.log_path = self.state_dir / "audit.jsonl"
        self.dry_run = dry_run
        self.state = self._load_state()

    def _load_state(self) -> dict[str, Any]:
        try:
            return json.loads(self.state_path.read_text(encoding="utf-8"))
        except FileNotFoundError:
            return {"date": "", "agent_jobs": 0, "attempts": {}, "comments": []}

    def save(self) -> None:
        temporary = self.state_path.with_suffix(".tmp")
        temporary.write_text(json.dumps(self.state, indent=2, sort_keys=True) + "\n", encoding="utf-8")
        os.chmod(temporary, 0o600)
        temporary.replace(self.state_path)

    def log(self, event: str, **fields: Any) -> None:
        record = {"time": utcnow(), "event": event, **fields}
        with self.log_path.open("a", encoding="utf-8") as handle:
            handle.write(json.dumps(record, sort_keys=True) + "\n")
        print(json.dumps(record, sort_keys=True))

    def run(self, command: list[str], *, cwd: Path | None = None, input_text: str | None = None) -> str:
        completed = subprocess.run(
            command, cwd=cwd, input=input_text, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE
        )
        if completed.returncode != 0:
            detail = (completed.stderr or completed.stdout).strip()[-1200:]
            if command and command[0] == "gh" and re.search(r"auth|credential|401|403|token", detail, re.I):
                raise AuthError(detail)
            raise ControllerError(f"{' '.join(command[:4])} failed: {detail}")
        return completed.stdout

    def gh_json(self, arguments: list[str]) -> Any:
        output = self.run(["gh", *arguments, "--repo", self.repo])
        return json.loads(output or "null")

    def auth_preflight(self) -> None:
        self.run(["gh", "auth", "status", "--hostname", "github.com"])
        login = json.loads(self.run(["gh", "api", "user"]))["login"]
        expected = self.config.get("github_login")
        if expected and login != expected:
            raise AuthError(f"authenticated as {login}, expected {expected}")
        self.log("auth_ok", login=login)

    def reset_daily_cap(self) -> None:
        today = dt.datetime.now(dt.timezone.utc).date().isoformat()
        if self.state.get("date") != today:
            self.state["date"] = today
            self.state["agent_jobs"] = 0
            self.save()

    def agent_slot(self) -> None:
        self.reset_daily_cap()
        maximum = int(self.config.get("max_agent_jobs_per_day", 6))
        if int(self.state.get("agent_jobs", 0)) >= maximum:
            raise ControllerError(f"daily confined-agent cap reached ({maximum})")
        self.state["agent_jobs"] = int(self.state.get("agent_jobs", 0)) + 1
        self.save()

    def agent_slots_available(self, required: int) -> bool:
        self.reset_daily_cap()
        maximum = int(self.config.get("max_agent_jobs_per_day", 6))
        return int(self.state.get("agent_jobs", 0)) + required <= maximum

    def labels(self, number: int, *labels: str) -> None:
        if self.dry_run:
            self.log("dry_run_labels", number=number, labels=labels)
            return
        self.run(["gh", "issue", "edit", str(number), "--repo", self.repo, "--add-label", ",".join(labels)])

    def comment_once(self, number: int, key: str, body: str) -> None:
        marker = f"{number}:{key}"
        comments = self.state.setdefault("comments", [])
        if marker in comments:
            return
        if not self.dry_run:
            self.run(["gh", "issue", "comment", str(number), "--repo", self.repo, "--body-file", "-"], input_text=body)
        comments.append(marker)
        self.save()

    def changed_files(self, number: int) -> list[dict[str, Any]]:
        pages = json.loads(self.run([
            "gh", "api", "--paginate", "--slurp", f"repos/{self.repo}/pulls/{number}/files",
        ]))
        return [
            {key: entry.get(key) for key in ("filename", "status", "changes", "patch")}
            for page in pages
            for entry in page
        ]

    def add_tree_modes(self, sha: str, files: list[dict[str, Any]]) -> list[dict[str, Any]]:
        tree = json.loads(self.run(["gh", "api", f"repos/{self.repo}/git/trees/{sha}?recursive=1"]))
        if tree.get("truncated"):
            return [*files, {"filename": "<repository tree>", "status": "truncated-tree", "changes": 0}]
        modes = {entry.get("path"): entry.get("mode") for entry in tree.get("tree", [])}
        return [{**entry, "git_mode": modes.get(entry.get("filename"), "")} for entry in files]

    def required_check_passed(self, sha: str) -> bool:
        checks = json.loads(self.run([
            "gh", "api", f"repos/{self.repo}/commits/{sha}/check-runs",
            "--jq", ".check_runs | map({name, conclusion})",
        ]))
        return any(check["name"] == "Required PR checks" and check["conclusion"] == "success" for check in checks)

    def checkout_sha(self, sha: str, destination: Path) -> None:
        self.run(["git", "clone", "--quiet", "--filter=blob:none", f"https://github.com/{self.repo}.git", str(destination)])
        self.run(["git", "checkout", "--quiet", "--detach", sha], cwd=destination)
        actual = self.run(["git", "rev-parse", "HEAD"], cwd=destination).strip()
        if actual != sha:
            raise ControllerError(f"checkout mismatch: expected {sha}, got {actual}")

    @staticmethod
    def remove_git_metadata(checkout: Path, *, keep_repository: bool) -> None:
        git_dir = checkout / ".git"
        if keep_repository:
            shutil.rmtree(git_dir / "logs", ignore_errors=True)
        else:
            shutil.rmtree(git_dir, ignore_errors=True)

    def review_pr(self, pull: dict[str, Any]) -> bool:
        number = int(pull["number"])
        sha = str(pull["headRefOid"])
        if pull.get("isDraft") or "no-auto-merge" in {label["name"] for label in pull.get("labels", [])}:
            return False
        if self.state.setdefault("rejected_revisions", {}).get(str(number)) == sha:
            self.log("pr_waiting_revision", number=number, sha=sha)
            return False
        files = self.changed_files(number)
        decision = classify(self.add_tree_modes(sha, files))
        if not decision.autonomous:
            self.labels(number, "human-review-required")
            self.comment_once(number, f"risk-{sha}", "Autonomous merge is disabled for this exact revision:\n\n- " + "\n- ".join(decision.reasons))
            self.log("pr_high_risk", number=number, sha=sha, reasons=decision.reasons)
            return True
        if not self.required_check_passed(sha):
            self.log("pr_waiting_ci", number=number, sha=sha)
            return False
        merge_meta = self.gh_json([
            "pr", "view", str(number), "--json", "headRefOid,baseRefOid,mergeStateStatus"
        ])
        if merge_meta.get("headRefOid") != sha or merge_meta.get("mergeStateStatus") != "CLEAN":
            self.log("pr_waiting_current_base", number=number, sha=sha, merge_state=merge_meta.get("mergeStateStatus"))
            return False
        if not self.agent_slots_available(2):
            self.log("pr_waiting_agent_budget", number=number, sha=sha, required=2)
            return False

        attempt_key = f"pr:{number}:{sha}"
        attempts = self.state.setdefault("attempts", {})
        maximum = int(self.config.get("max_attempts_per_item", 3))
        if int(attempts.get(attempt_key, 0)) >= maximum:
            self.labels(number, "human-review-required", "agent:failed")
            self.comment_once(number, f"review-cap-{sha}", f"The confined review attempt cap ({maximum}) was reached for this revision.")
            return True
        attempts[attempt_key] = int(attempts.get(attempt_key, 0)) + 1
        self.save()

        context = json.dumps({
            **{key: pull.get(key) for key in ("number", "title", "body", "author", "url")},
            "base_sha": merge_meta.get("baseRefOid"),
            "head_sha": sha,
            "changed_files": files,
        }, indent=2)
        reviews: list[dict[str, Any]] = []
        with tempfile.TemporaryDirectory(prefix=f"sparecycles-pr-{number}-") as temporary:
            checkout = Path(temporary) / "repo"
            self.checkout_sha(sha, checkout)
            self.remove_git_metadata(checkout, keep_repository=False)
            for focus in ("correctness, regression tests, and specification", "security, privacy, abuse resistance, and maintainability"):
                self.auth_preflight()
                self.agent_slot()
                reviews.append(agent.review(checkout, context, focus))

        latest_meta = self.gh_json([
            "pr", "view", str(number), "--json", "headRefOid,baseRefOid,mergeStateStatus"
        ])
        latest = latest_meta["headRefOid"]
        if latest != sha or latest_meta.get("baseRefOid") != merge_meta.get("baseRefOid") or latest_meta.get("mergeStateStatus") != "CLEAN" or not self.required_check_passed(sha):
            self.log("pr_changed_during_review", number=number, old_sha=sha, new_sha=latest)
            return True
        if not all(review.get("verdict") == "approve" for review in reviews):
            self.state.setdefault("rejected_revisions", {})[str(number)] = sha
            self.save()
            self.labels(number, "agent:changes-requested")
            summary = "\n\n".join(f"Reviewer {index + 1}: {review.get('summary', '')}" for index, review in enumerate(reviews))
            self.comment_once(number, f"review-{sha}", "Two confined reviews ran against commit `" + sha + "`. Changes are required.\n\n" + summary)
            self.log("pr_review_rejected", number=number, sha=sha, reviews=reviews)
            return True
        if self.dry_run:
            self.log("dry_run_merge", number=number, sha=sha, reviews=reviews)
            return True
        self.auth_preflight()
        self.run(["gh", "pr", "merge", str(number), "--repo", self.repo, "--squash", "--delete-branch", "--match-head-commit", sha])
        self.log("pr_merged", number=number, sha=sha, reviews=reviews)
        return True

    def implement_issue(self, issue: dict[str, Any]) -> bool:
        number = int(issue["number"])
        attempts = self.state.setdefault("attempts", {})
        key = f"issue:{number}"
        maximum = int(self.config.get("max_attempts_per_item", 3))
        if not self.agent_slots_available(1):
            self.log("issue_waiting_agent_budget", number=number, required=1)
            return False
        if int(attempts.get(key, 0)) >= maximum:
            self.labels(number, "human-review-required", "agent:failed")
            self.comment_once(number, "attempt-cap", f"The autonomous attempt cap ({maximum}) was reached. A human must decide the next step.")
            return True
        attempts[key] = int(attempts.get(key, 0)) + 1
        self.save()
        context = json.dumps(issue, indent=2)
        branch = f"agent/issue-{number}"
        with tempfile.TemporaryDirectory(prefix=f"sparecycles-issue-{number}-") as temporary:
            checkout = Path(temporary) / "repo"
            self.run(["git", "clone", "--quiet", "--filter=blob:none", f"https://github.com/{self.repo}.git", str(checkout)])
            self.run(["git", "checkout", "-b", branch, "origin/main"], cwd=checkout)
            self.remove_git_metadata(checkout, keep_repository=True)
            self.agent_slot()
            result = agent.build(checkout, context)
            modified = self.run(["git", "diff", "--name-only", "--no-renames"], cwd=checkout).splitlines()
            untracked = self.run(["git", "ls-files", "--others", "--exclude-standard"], cwd=checkout).splitlines()
            names = sorted(set(modified + untracked))
            metadata = [
                {"filename": name, "status": "symlink" if (checkout / name).is_symlink() else "modified", "changes": 0}
                for name in names
            ]
            decision = classify(metadata)
            if result.get("result") != "changed" or not names:
                self.labels(number, "human-review-required", "agent:blocked")
                self.comment_once(number, f"blocked-{attempts[key]}", "The confined builder could not make a safe change: " + str(result.get("summary", "blocked")))
                return True
            if not decision.autonomous:
                self.labels(number, "human-review-required", "agent:blocked")
                self.comment_once(number, f"builder-risk-{attempts[key]}", "The proposed edit crossed the autonomous boundary:\n\n- " + "\n- ".join(decision.reasons))
                return True
            if self.dry_run:
                self.log("dry_run_issue_build", number=number, files=names, result=result)
                return True
            self.run(["git", "config", "user.name", "spare-cycles-maintainer"], cwd=checkout)
            self.run(["git", "config", "user.email", "41898282+github-actions[bot]@users.noreply.github.com"], cwd=checkout)
            self.run(["git", "add", "--", *names], cwd=checkout)
            self.run(["git", "commit", "-m", f"Resolve issue #{number}"], cwd=checkout)
            self.auth_preflight()
            self.run(["git", "push", "--force-with-lease", "origin", branch], cwd=checkout)
            body = f"Closes #{number}\n\nConfined AI builder: {result.get('summary', '')}\n\nTests run on GitHub-hosted CI; no contributor code was executed by the maintainer host."
            self.run(["gh", "pr", "create", "--repo", self.repo, "--base", "main", "--head", branch,
                      "--title", f"Resolve #{number}: {issue['title']}", "--body", body, "--label", "automation,agent:auto-merge"])
            self.labels(number, "agent:claimed")
            self.log("issue_pr_opened", number=number, branch=branch, files=names)
            return True

    def once(self) -> None:
        self.auth_preflight()
        self.reset_daily_cap()
        maximum_jobs = int(self.config.get("max_agent_jobs_per_day", 6))
        if int(self.state.get("agent_jobs", 0)) >= maximum_jobs:
            self.log("run_complete", handled=0, agent_jobs=self.state.get("agent_jobs", 0), reason="daily-agent-cap")
            return
        handled = 0
        maximum = int(self.config.get("max_items_per_run", 2))
        pulls = self.gh_json(["pr", "list", "--state", "open", "--limit", "30", "--json",
                              "number,title,body,url,headRefOid,baseRefOid,isDraft,labels,author"])
        for pull in pulls:
            if handled >= maximum:
                break
            if self.review_pr(pull):
                handled += 1
        if handled < maximum:
            issues = self.gh_json(["issue", "list", "--state", "open", "--label", "agent:ready", "--limit", "10",
                                   "--json", "number,title,body,url,labels,author"])
            for issue in issues:
                if handled >= maximum:
                    break
                labels = {label["name"] for label in issue.get("labels", [])}
                if not labels.intersection({"agent:claimed", "human-review-required", "agent:blocked"}):
                    if self.implement_issue(issue):
                        handled += 1
        self.save()
        self.log("run_complete", handled=handled, agent_jobs=self.state.get("agent_jobs", 0))


def load_config(path: Path) -> dict[str, Any]:
    config = json.loads(path.read_text(encoding="utf-8"))
    required = {"repo", "state_dir"}
    missing = required - config.keys()
    if missing:
        raise ControllerError(f"missing config keys: {', '.join(sorted(missing))}")
    return config


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--config", type=Path, default=Path("~/.config/spare-cycles-maintainer/config.json").expanduser())
    parser.add_argument("--dry-run", action="store_true")
    args = parser.parse_args()
    config = load_config(args.config)
    state_dir = Path(config["state_dir"]).expanduser()
    state_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
    try:
        with (state_dir / "controller.lock").open("w") as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                print("another maintainer run is active")
                return 0
            Controller(config, dry_run=args.dry_run).once()
        return 0
    except AuthError as error:
        print(f"AUTHENTICATION BLOCKED: {error}", file=sys.stderr)
        return 20
    except (ControllerError, agent.AgentError, subprocess.TimeoutExpired) as error:
        print(f"MAINTAINER FAILED: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
