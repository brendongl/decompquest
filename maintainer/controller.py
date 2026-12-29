#!/usr/bin/env python3
"""Bounded autonomous maintainer.

Loop design contract:
1. Healthy/done is machine-decidable: exact-head hosted CI succeeds, every required fresh reviewer approves,
   the pull request is current with main, and GitHub confirms the squash merge.
2. Boundaries: never execute contributor code locally; never expose credentials to a worker; never modify or
   merge constitutional paths; never weaken a check; never publish a release or contact an upstream project.
3. Retry/escalation: two items/run, three attempts/item/revision and six worker jobs/UTC day; then label and stop.
4. Independent judge: GitHub-hosted CI plus fresh confined correctness, security and test-integrity reviewers.
5. Routine product work may finish automatically; policy, credentials, releases and security controls stop for
   the owner. Audit output is append-only and systemd supplies durable recurrence.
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
from contextlib import contextmanager, nullcontext
from dataclasses import dataclass
from io import StringIO
from itertools import chain
from pathlib import Path
from typing import Any, Callable, Iterable

if __package__:
    from . import agent, script_reader
    from .policy import classify, public_reason, record_comment, record_id
else:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    import agent
    import script_reader
    from policy import classify, public_reason, record_comment, record_id


class ControllerError(RuntimeError):
    pass


class AuthError(ControllerError):
    pass


# Things that must never reach a public issue written by an agent.
PERSONAL = re.compile(r"/home/|/Users/|[\w.+-]+@[\w-]+\.\w+|\b(?:\d{1,3}\.){3}(?!0\b)\d{1,3}\b")
STOP_LABELS = {"no-auto-merge", "agent:blocked", "agent:failed"}
MAX_PULL_PAGES = 2  # 30 pulls per page, including those still waiting for CI.


@dataclass(frozen=True)
class Conflict:
    mode: str
    width: int
    originals: tuple[str, str]


def public_text(text: object) -> str:
    return public_reason(text, private=(Path.home().name, os.uname().nodename))


def public_risks(reasons: tuple[str, ...]) -> str:
    # Keep the fixed policy categories readable. Only the path comes from the checkout.
    return "\n- ".join(category + separator + public_text(path)
                       for category, separator, path in (reason.partition(": ") for reason in reasons))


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
        self.login = ""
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
        self.login = login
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

    @contextmanager
    def count_attempt(self, counters: dict, key: str):
        """Reserve before launch. An outage only refunds this item, never the daily job budget."""
        previous = counters.get(key)
        counters[key] = int(previous or 0) + 1
        self.save()
        try:
            yield
        except (agent.SandboxError, agent.UsageLimit):
            if previous is None:
                del counters[key]
            else:
                counters[key] = previous
            self.save()
            raise

    def owner(self) -> str:
        return str(self.config.get("github_login") or "")

    def full_auto(self) -> bool:
        return bool(self.config.get("full_auto")) and bool(self.owner())

    def owns_issue(self, issue: dict[str, Any]) -> bool:
        return self.full_auto() and (issue.get("author") or {}).get("login") == self.owner()

    def owns_pull(self, pull: dict[str, Any]) -> bool:
        """The owner's own branch, and for an agent's branch an issue the owner wrote."""
        if not self.full_auto() or pull.get("isCrossRepository") is not False:
            return False
        if (pull.get("author") or {}).get("login") != self.owner():
            return False
        built = re.fullmatch(r"agent/issue-(\d+)", str(pull.get("headRefName", "")))
        if not built:
            return True
        return self.owns_issue(self.gh_json(["issue", "view", built.group(1), "--json", "author"]))

    def check_failure(self, sha: str) -> str:
        """The end of the failing CI log for this commit, or "" if the required check has not failed."""
        checks = json.loads(self.run([
            "gh", "api", f"repos/{self.repo}/commits/{sha}/check-runs",
            "--jq", ".check_runs | map({name, conclusion})",
        ]))
        if not any(check["name"] == "Required PR checks" and check["conclusion"] == "failure" for check in checks):
            return ""
        log = []
        for entry in self.gh_json(["run", "list", "--commit", sha, "--json", "databaseId,conclusion"]):
            if entry.get("conclusion") == "failure":
                log.append(self.run(["gh", "run", "view", str(entry["databaseId"]), "--log-failed", "--repo", self.repo])[-6000:])
        return "\n".join(log)[-12000:] or "Required PR checks failed; no log was available."

    def labels(self, number: int, *labels: str) -> None:
        if self.dry_run:
            self.log("dry_run_labels", number=number, labels=labels)
            return
        self.run(["gh", "issue", "edit", str(number), "--repo", self.repo, "--add-label", ",".join(labels)])

    def remove_labels(self, number: int, *labels: str) -> None:
        if self.dry_run:
            self.log("dry_run_remove_labels", number=number, labels=labels)
            return
        self.run(["gh", "issue", "edit", str(number), "--repo", self.repo, "--remove-label", ",".join(labels)])

    def comment_once(self, number: int, key: str, body: str) -> None:
        marker = f"{number}:{key}"
        comments = self.state.setdefault("comments", [])
        if marker in comments:
            return
        if not self.dry_run:
            self.run(["gh", "issue", "comment", str(number), "--repo", self.repo, "--body-file", "-"], input_text=body)
        comments.append(marker)
        self.save()

    def record(self, event: str, number: int, head: str, base: str, reviews: list[dict[str, Any]] | None = None,
               *, previous: str = "") -> None:
        """Say in public what just happened. Queued first, so a comment that fails is tried again next run."""
        if self.dry_run:
            self.log("dry_run_public_record", number=number, record=event, sha=head)
            return
        try:
            body = record_comment(event, number, head, base, at=utcnow(), engine=agent.ENGINE["name"], reviews=reviews,
                                  previous=previous, private=(Path.home().name, os.uname().nodename))
        except ValueError as error:
            self.log("public_record_refused", number=number, record=event, sha=head, reason=str(error))
            return
        waiting = self.state.setdefault("public_records", {})
        waiting.setdefault(f"{number}:{event}:{head}:{base}", {"number": number, "body": body, "tries": 0})
        self.save()
        self.post_records()

    def post_records(self) -> None:
        """Post waiting records once each. They only describe finished work, so no failure here may stop a run."""
        waiting = self.state.get("public_records", {})
        if self.dry_run or not waiting:
            return
        for key, item in list(waiting.items()):
            try:
                self.auth_preflight()
                number = int(item["number"])
                pages = json.loads(self.run([
                    "gh", "api", "--paginate", "--slurp", f"repos/{self.repo}/issues/{number}/comments?per_page=100",
                ]))
                # GitHub is asked, not our own state: an earlier try may have posted and then failed.
                posted = {record_id(str(comment.get("body") or "")) for page in pages for comment in page
                          if (comment.get("user") or {}).get("login") == self.login}
                if record_id(item["body"]) not in posted:
                    self.run(["gh", "issue", "comment", str(number), "--repo", self.repo, "--body-file", "-"],
                             input_text=item["body"])
                del waiting[key]
                self.log("public_record_posted", record=key)
            except Exception as error:  # deliberately broad, see the docstring
                item["tries"] = int(item.get("tries", 0)) + 1
                if item["tries"] >= 20:
                    del waiting[key]
                self.log("public_record_failed", record=key, tries=item["tries"], dropped=key not in waiting, error=str(error))
            self.save()

    def changed_files(self, number: int) -> list[dict[str, Any]]:
        pages = json.loads(self.run([
            "gh", "api", "--paginate", "--slurp", f"repos/{self.repo}/pulls/{number}/files",
        ]))
        return [
            {key: entry.get(key) for key in ("filename", "status", "changes", "additions", "deletions", "patch")}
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

    @staticmethod
    def detach_git_metadata(checkout: Path, destination: Path) -> None:
        git_dir = checkout / ".git"
        if not git_dir.is_dir() or destination.exists():
            raise ControllerError("cannot isolate repository metadata")
        shutil.move(str(git_dir), str(destination))

    @staticmethod
    def restore_git_metadata(checkout: Path, source: Path) -> None:
        git_dir = checkout / ".git"
        if checkout.is_symlink() or git_dir.is_symlink() or git_dir.exists() or not source.is_dir():
            raise ControllerError("worker attempted to create repository metadata")
        shutil.move(str(source), str(git_dir))

    @staticmethod
    def is_agent_pull(pull: dict[str, Any]) -> bool:
        return "agent:auto-merge" in {label["name"] for label in pull.get("labels", [])}

    @staticmethod
    def safe_branch(branch: str) -> bool:
        return bool(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._/-]{0,199}", branch)) and ".." not in branch

    @staticmethod
    def git_records(checkout: Path, *args: str, paths: list[str] | None = None) -> list[str]:
        """Preserve literal filenames, including tabs and newlines, without Git quoting or text conversion."""
        command = ["git", "--literal-pathspecs", *args, "-z"]
        if paths is not None:
            command.extend(["--", *paths])
        result = subprocess.run(command, cwd=checkout, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        if result.returncode:
            raise ControllerError(f"git {args[0]} failed: {os.fsdecode(result.stderr[-600:])}")
        return [os.fsdecode(record) for record in result.stdout.split(b"\0") if record]

    def worker_changes(self, checkout: Path, *, include_ignored: bool = False) -> list[dict[str, str]]:
        modified = self.git_records(checkout, "diff", "--name-only", "--no-renames")
        exclusions = [] if include_ignored else ["--exclude-standard"]
        untracked = self.git_records(checkout, "ls-files", "--others", *exclusions)
        return [
            {"filename": name, "status": "symlink" if self.has_symlink(checkout, name) else "modified"}
            for name in sorted(set(modified + untracked))
        ]

    @staticmethod
    def has_symlink(checkout: Path, name: str) -> bool:
        # Walk from the root, stopping before even inspecting a child of a symlink.
        path = checkout
        for part in Path(name).parts:
            path = path / part
            if path.is_symlink():
                return True
        return False

    def merge_main(self, checkout: Path) -> dict[str, Conflict] | None:
        """Return conflict metadata (width zero if unsupported), or None if no merge is pending."""
        completed = subprocess.run(["git", "merge", "--no-commit", "--no-ff", "origin/main"], cwd=checkout,
                                   stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        stages: dict[str, dict[str, tuple[str, str]]] = {}
        for record in self.git_records(checkout, "ls-files", "--unmerged"):
            info, name = record.split("\t", 1)
            mode, blob, stage = info.split()
            stages.setdefault(name, {})[stage] = mode, blob
        if completed.returncode and (completed.returncode != 1 or not stages):
            raise ControllerError(f"merging main failed: {os.fsdecode((completed.stderr or completed.stdout)[-600:])}")
        if not (checkout / ".git/MERGE_HEAD").is_file():
            return None
        conflicts = {}
        for name, entries in stages.items():
            conflicts[name] = Conflict("", 0, ("", ""))
            # Both sides must have the same regular file mode. Never implicitly resolve a deletion,
            # mode change or binary conflict by staging whatever Git left on disk.
            modes = {mode for mode, _ in entries.values()}
            if not {"2", "3"} <= entries.keys() or modes not in ({"100644"}, {"100755"}):
                continue
            path = checkout / name
            if self.has_symlink(checkout, name) or not path.is_file():
                continue
            # Learn the actual marker width before the worker can change the file or its attributes.
            data = path.read_bytes()
            if b"\0" not in data:
                opening = {len(m) for m in re.findall(rb"^(<+) ", data, re.M)}
                middle = {len(m) for m in re.findall(rb"^(=+)\r?$", data, re.M)}
                closing = {len(m) for m in re.findall(rb"^(>+) ", data, re.M)}
                widths = opening & middle & closing
                if len(widths) == 1:
                    mode, ours = entries["2"]
                    conflicts[name] = Conflict(mode, widths.pop(), (ours, entries["3"][1]))
        return conflicts

    @staticmethod
    def has_conflict_markers(checkout: Path, name: str, conflict: Conflict) -> bool:
        # A separator occupies the entire line. A longer Setext heading is ordinary text.
        widths = {conflict.width, 7}
        separators = {"=" * width for width in widths}
        labelled = {c * width for c in "<>|" for width in widths}

        def marker(line: str) -> bool:
            return line in separators or bool(line and line.split(None, 1)[0] in labelled)

        def contexts(lines: Iterable[str]) -> set | None:
            # Match both position and neighbours so repeated text cannot disguise a moved separator.
            found = set()
            before = line = None
            for number, after in enumerate(chain(lines, [None])):
                if line is not None:
                    if "\0" in line:
                        return None
                    if marker(line.strip()):
                        found.add((number, before, line, after))
                before, line = line, after
            return found

        with (checkout / name).open(encoding="utf-8", errors="surrogateescape") as proposed:
            remaining = contexts(proposed)
        if remaining is None:
            return True
        if not remaining:
            return False
        for blob in conflict.originals:
            original = subprocess.check_output(["git", "cat-file", "blob", blob], cwd=checkout)
            allowed = contexts(StringIO(original.decode("utf-8", "surrogateescape"), newline=None))
            if allowed is None or not remaining <= allowed:
                return True
        return False

    def main_sha(self) -> str:
        """Main's commit now, from Git. While a pull request conflicts, GitHub leaves its ``baseRefOid`` at an older main."""
        answer = self.run(["git", "ls-remote", "--refs", f"https://github.com/{self.repo}.git", "refs/heads/main"]).split()
        if not answer:
            raise ControllerError("main could not be read")
        return answer[0]

    def conflict_current(self, number: int, branch: str, sha: str, trusted: bool, main: str) -> bool:
        self.auth_preflight()
        latest = self.gh_json(["pr", "view", str(number), "--json",
                               "state,isDraft,labels,author,isCrossRepository,headRefName,headRefOid,baseRefName"])
        if (latest.get("state") != "OPEN" or latest.get("isDraft") is not False
                or latest.get("isCrossRepository") is not False or latest.get("headRefName") != branch
                or latest.get("headRefOid") != sha or latest.get("baseRefName") != "main" or main and self.main_sha() != main
                or {label["name"] for label in latest["labels"]} & (STOP_LABELS | {"human-review-required"})
                or not (self.owns_pull(latest) if trusted else self.is_agent_pull(latest))):
            self.log("pr_conflict_changed", number=number, sha=sha)
            return False
        return True

    def push_conflict(self, checkout: Path, number: int, branch: str, sha: str, trusted: bool, names: list[str]) -> bool:
        if self.dry_run:
            self.log("dry_run_pr_repair", number=number, sha=sha, files=names)
            return False
        self.run(["git", "commit", "-m", f"Merge main into #{number}"], cwd=checkout)
        new, previous, main = self.run(["git", "show", "-s", "--format=%H %P", "HEAD"], cwd=checkout).split()
        if previous != sha:
            self.log("pr_conflict_changed", number=number, sha=sha)
            return False
        if not self.conflict_current(number, branch, sha, trusted, main):
            return False
        ref = f"refs/heads/{branch}"
        try:
            self.run(["git", "push", f"--force-with-lease={ref}:{sha}", "origin", f"HEAD:{ref}"], cwd=checkout)
        except ControllerError:
            remote = self.run(["git", "ls-remote", "--refs", "origin", ref], cwd=checkout)
            actual = [oid for oid, name in (line.split() for line in remote.splitlines()) if name == ref]
            if actual == [sha]:
                raise
            if actual != [new]:
                self.log("pr_repair_stale", number=number, expected=sha, actual=actual)
                return False
        self.log("pr_conflict_resolved", number=number, old_sha=sha, main_sha=main, new_sha=new, files=names)
        self.record("conflict_resolved", number, new, main, previous=sha)
        return True

    def revision_exhausted(self, number: int, sha: str, *, can_label: Callable[[], bool] | None = None) -> bool:
        maximum = min(3, int(self.config.get("max_attempts_per_item", 3)))
        if int(self.state.setdefault("attempts", {}).get(f"pr:{number}:{sha}", 0)) < maximum:
            return False
        if can_label is not None and not can_label():
            return True
        self.labels(number, "human-review-required", "agent:failed")
        self.comment_once(number, f"review-cap-{sha}", f"The attempt cap ({maximum}) was reached for this revision.")
        return True

    def repair_agent_pull(self, pull: dict[str, Any], sha: str, reviews: list[dict[str, Any]],
                          *, conflicted: bool = False) -> bool:
        """Let a worker answer review findings, or with ``conflicted`` bring the branch up to date with main."""
        number = int(pull["number"])
        branch = str(pull.get("headRefName", ""))
        trusted = self.owns_pull(pull)
        if not (trusted or self.is_agent_pull(pull)) or not self.safe_branch(branch):
            return False
        main = ""  # the main that gets merged in; nothing to compare before that

        def can_label() -> bool:
            return not conflicted or self.conflict_current(number, branch, sha, trusted, main)

        if conflicted:
            if pull.get("baseRefName") != "main" or branch == "main" or pull.get("isCrossRepository") is not False:
                return False
            if self.revision_exhausted(number, sha, can_label=can_label):
                return True
        # Conflicts come from other merges, not from this change, so they do not use up its repairs.
        repairs = self.state.setdefault("conflict_repairs" if conflicted else "repairs", {})
        if int(repairs.get(str(number), 0)) >= int(self.config.get("max_repairs_per_pull", 4)):
            if not can_label():
                return True
            self.labels(number, "agent:failed")
            self.comment_once(number, "repair-cap", "Automatic repairs did not converge; this needs a decision.")
            return True
        if not self.agent_slots_available(1):
            if not conflicted:
                self.state.setdefault("pending_repairs", {})[str(number)] = {"sha": sha, "reviews": reviews}
                self.save()
            self.log("pr_repair_waiting_budget", number=number, sha=sha)
            return False
        revision = self.count_attempt(self.state["attempts"], f"pr:{number}:{sha}") if conflicted else nullcontext()
        with revision, tempfile.TemporaryDirectory(prefix=f"sparecycles-repair-{number}-") as temporary:
            root = Path(temporary)
            checkout = root / "repo"
            metadata = root / "git-metadata"
            self.run(["git", "clone", "--quiet", "--filter=blob:none", f"https://github.com/{self.repo}.git", str(checkout)])
            self.run(["git", "checkout", "--quiet", "-b", branch, f"origin/{branch}"], cwd=checkout)
            actual = self.run(["git", "rev-parse", "HEAD"], cwd=checkout).strip()
            if actual != sha:
                self.log("pr_repair_stale", number=number, expected=sha, actual=actual)
                return True
            self.run(["git", "config", "user.name", "spare-cycles-maintainer"], cwd=checkout)
            self.run(["git", "config", "user.email", "41898282+github-actions[bot]@users.noreply.github.com"], cwd=checkout)
            try:
                conflicts = self.merge_main(checkout) if conflicted else {}
            except ControllerError as error:
                self.log("pr_conflict_merge_failed", number=number, sha=sha, error=str(error))
                return True
            if conflicts is None:
                self.log("pr_conflict_already_current", number=number, sha=sha)
                return True
            if conflicted and not conflicts:
                # GitHub's answer was out of date, or git manages by itself: no worker needed.
                self.push_conflict(checkout, number, branch, sha, trusted, [])
                return True
            if conflicted:
                main = (checkout / ".git/MERGE_HEAD").read_text().strip()
                if any(not conflict.width for conflict in conflicts.values()) or not classify(list(conflicts)).autonomous:
                    if not can_label():
                        return True
                    self.labels(number, "human-review-required", "agent:blocked")
                    self.comment_once(number, f"conflict-type-{sha}",
                                      "This merge includes a protected file or an unsupported conflict. "
                                      "Nothing was pushed. Please resolve the merge manually.")
                    self.log("pr_conflict_unsupported", number=number, sha=sha, files=list(conflicts))
                    return True
                reviews = [{"verdict": "request_changes", "summary": (
                    "This branch was merged with main and these files have conflict markers: " + ", ".join(conflicts)
                    + ". Resolve every marker so that both main's behaviour and this pull request's intent survive. "
                    "Change nothing else.")}]
            self.detach_git_metadata(checkout, metadata)
            self.auth_preflight()
            self.agent_slot()
            context = json.dumps({
                "number": number,
                "title": pull.get("title"),
                "body": pull.get("body"),
                "head_sha": sha,
                "reviews": reviews,
            }, indent=2)
            # Stays pending until it is pushed or refused, so a timeout or empty quota does not strand the PR.
            # A conflict needs no such note: GitHub keeps reporting it.
            if not conflicted:
                self.state.setdefault("pending_repairs", {})[str(number)] = {"sha": sha, "reviews": reviews}
            try:
                with self.count_attempt(repairs, str(number)):
                    result = agent.revise(checkout, context, trusted=trusted and not conflicted)
            finally:
                self.restore_git_metadata(checkout, metadata)
            file_metadata = self.worker_changes(checkout, include_ignored=conflicted)
            names = [entry["filename"] for entry in file_metadata]
            decision = classify(file_metadata, trusted=trusted and not conflicted)
            outside = conflicted and set(names) != set(conflicts)
            if result.get("result") != "changed" or not names or not decision.autonomous or outside:
                if not can_label():
                    return True
                self.state.setdefault("pending_repairs", {}).pop(str(number), None)
                self.save()
                self.labels(number, "human-review-required", "agent:blocked")
                reasons = "; ".join(decision.reasons) if decision.reasons else str(result.get("summary", "blocked"))
                if outside:
                    reasons = "The worker changed files outside the merge conflicts. Please resolve this merge manually."
                self.comment_once(number, f"repair-blocked-{sha}",
                                  "The confined repair could not safely resolve this revision. " + public_text(reasons))
                self.log("pr_repair_blocked", number=number, sha=sha, files=names, reasons=decision.reasons, outside=outside)
                return True
            unresolved = [name for name, conflict in conflicts.items()
                          if not (checkout / name).is_file() or self.has_conflict_markers(checkout, name, conflict)]
            if unresolved:
                self.log("pr_conflict_unresolved", number=number, sha=sha, files=unresolved)
                return True
            if self.dry_run:
                self.log("dry_run_pr_repair", number=number, sha=sha, files=names)
                return True
            self.run(["git", "--literal-pathspecs", "add", "--", *names], cwd=checkout)
            if conflicted:
                staged = {}
                for record in self.git_records(checkout, "ls-files", "--stage", paths=names):
                    info, name = record.split("\t", 1)
                    mode, _, stage = info.split()
                    if stage == "0":
                        staged[name] = mode
                if staged != {name: conflict.mode for name, conflict in conflicts.items()}:
                    self.log("pr_conflict_mode_changed", number=number, sha=sha, files=names)
                    return True
                if not self.push_conflict(checkout, number, branch, sha, trusted, names):
                    return True
            else:
                self.run(["git", "commit", "-m", f"Address review findings for #{number}"], cwd=checkout)
                self.auth_preflight()
                self.run(["git", "push", "origin", f"HEAD:{branch}"], cwd=checkout)
                self.log("pr_repair_pushed", number=number, old_sha=sha, files=names)
            self.state.setdefault("pending_repairs", {}).pop(str(number), None)
            self.save()
            self.remove_labels(number, "agent:changes-requested")
            return True

    def triage_issue(self, issue: dict[str, Any]) -> bool:
        number = int(issue["number"])
        labels = {label["name"] for label in issue.get("labels", [])}
        eligible_labels = {"bug", "enhancement", "documentation"}
        blocked_labels = {"project-policy", "question", "security", "no-auto-merge", "human-review-required"}
        if not labels.intersection(eligible_labels) or labels.intersection(blocked_labels):
            return False
        if not self.agent_slots_available(1):
            self.log("issue_triage_waiting_budget", number=number)
            return False
        key = f"triage:{number}"
        attempts = self.state.setdefault("attempts", {})
        maximum = int(self.config.get("max_attempts_per_item", 3))
        if int(attempts.get(key, 0)) >= maximum:
            self.labels(number, "human-review-required", "agent:failed")
            return True
        with self.count_attempt(attempts, key), tempfile.TemporaryDirectory(prefix=f"sparecycles-triage-{number}-") as temporary:
            self.auth_preflight()
            self.agent_slot()
            result = agent.triage(Path(temporary), json.dumps(issue, indent=2))
        if result.get("eligible") and result.get("routine_scope") in {"documentation", "product-code"}:
            self.labels(number, "agent:ready")
            self.comment_once(number, "auto-triage", "The confined triager found a concrete routine change. It is queued for bounded implementation.\n\n" + str(result.get("summary", "")))
            self.log("issue_auto_ready", number=number, result=result)
        else:
            self.labels(number, "human-review-required", "agent:blocked")
            self.comment_once(number, "auto-triage-blocked", "Autonomous triage stopped for a person: " + str(result.get("summary", "unclear or protected scope")))
            self.log("issue_triage_blocked", number=number, result=result)
        return True

    def review_pr(self, pull: dict[str, Any]) -> bool:
        number = int(pull["number"])
        sha = str(pull["headRefOid"])
        pull_labels = {label["name"] for label in pull.get("labels", [])}
        if pull.get("isDraft") or pull_labels.intersection(STOP_LABELS):
            return False
        trusted = self.owns_pull(pull)
        escalated = self.state.setdefault("escalated_revisions", {})
        revision = {"sha": sha, "base": pull.get("baseRefName"), "trusted": trusted}
        if "human-review-required" in pull_labels:
            if not trusted or escalated.get(str(number)) == revision:
                return False
            self.remove_labels(number, "human-review-required")
        escalated.pop(str(number), None)
        pending_repair = self.state.setdefault("pending_repairs", {}).get(str(number))
        if pending_repair and pending_repair.get("sha") == sha and (trusted or self.is_agent_pull(pull)):
            return self.repair_agent_pull(pull, sha, list(pending_repair.get("reviews", [])))
        if self.state.setdefault("rejected_revisions", {}).get(str(number)) == sha:
            self.log("pr_waiting_revision", number=number, sha=sha)
            return False
        files = self.changed_files(number)
        decision = classify(self.add_tree_modes(sha, files), trusted=trusted)
        if not decision.autonomous:
            self.labels(number, "human-review-required")
            self.comment_once(number, f"risk-{sha}", "Autonomous merge is disabled for this exact revision:\n\n- "
                              + public_risks(decision.reasons))
            escalated[str(number)] = revision
            self.save()
            self.log("pr_high_risk", number=number, sha=sha, reasons=decision.reasons)
            return True
        # GitHub does not run checks on a branch that conflicts with main, so this comes before waiting for them.
        if trusted or self.is_agent_pull(pull):
            status = self.gh_json(["pr", "view", str(number), "--json", "mergeStateStatus,baseRefName"])
            if status.get("mergeStateStatus") == "DIRTY":
                if status.get("baseRefName") != "main":
                    return False
                return self.repair_agent_pull({**pull, "baseRefName": "main"}, sha, [], conflicted=True)
        if not self.required_check_passed(sha):
            failure = self.check_failure(sha) if trusted else ""
            if failure and self.state.setdefault("repaired_ci", {}).get(str(number)) != sha:
                self.state["repaired_ci"][str(number)] = sha
                self.save()
                return self.repair_agent_pull(pull, sha, [{"verdict": "request_changes", "summary": "CI failed:\n" + failure}])
            self.log("pr_waiting_ci", number=number, sha=sha)
            return False
        merge_meta = self.gh_json([
            "pr", "view", str(number), "--json", "headRefOid,baseRefOid,mergeStateStatus"
        ])
        merge_state = merge_meta.get("mergeStateStatus")
        if merge_meta.get("headRefOid") != sha:
            self.log("pr_changed_before_review", number=number, sha=sha)
            return True
        if merge_state == "BEHIND" and (trusted or self.is_agent_pull(pull)):
            if not self.dry_run:
                self.auth_preflight()
                # A merge, not a rebase: replaying the commits would run into conflicts that were already resolved.
                self.run(["gh", "pr", "update-branch", str(number), "--repo", self.repo])
            self.log("agent_pr_branch_updated", number=number, old_sha=sha)
            return True
        if merge_state != "CLEAN":
            self.log("pr_waiting_current_base", number=number, sha=sha, merge_state=merge_meta.get("mergeStateStatus"))
            return False
        required_reviews = decision.review_count
        if not self.agent_slots_available(required_reviews):
            self.log("pr_waiting_agent_budget", number=number, sha=sha, required=required_reviews)
            return False

        if self.revision_exhausted(number, sha):
            return True
        context = json.dumps({
            **{key: pull.get(key) for key in ("number", "title", "body", "author", "url")},
            "base_sha": merge_meta.get("baseRefOid"),
            "head_sha": sha,
            "changed_files": files,
        }, indent=2)
        reviews: list[dict[str, Any]] = []
        with self.count_attempt(self.state["attempts"], f"pr:{number}:{sha}"), tempfile.TemporaryDirectory(prefix=f"sparecycles-pr-{number}-") as temporary:
            checkout = Path(temporary) / "repo"
            self.checkout_sha(sha, checkout)
            self.remove_git_metadata(checkout, keep_repository=False)
            focuses = [
                "correctness, regressions, user behavior, and specification",
                "security, privacy, prompt-injection resistance, abuse resistance, and maintainability",
            ]
            if required_reviews == 3:
                focuses.append("test integrity: detect weakened, deleted, gamed or insufficient tests and require evidence for the changed behavior")
            for focus in focuses:
                self.auth_preflight()
                self.agent_slot()
                reviews.append(agent.review(checkout, context, focus))
        if all(review.get("verdict") == "approve" for review in reviews):
            self.record("approved", number, sha, str(merge_meta.get("baseRefOid")), reviews)

        latest_meta = self.gh_json([
            "pr", "view", str(number), "--json", "headRefOid,baseRefOid,mergeStateStatus"
        ])
        latest = latest_meta["headRefOid"]
        if latest != sha or latest_meta.get("baseRefOid") != merge_meta.get("baseRefOid") or latest_meta.get("mergeStateStatus") != "CLEAN" or not self.required_check_passed(sha):
            self.log("pr_changed_during_review", number=number, old_sha=sha, new_sha=latest)
            return True
        blocking = [review for review in reviews if review.get("verdict") != "approve"]
        if trusted:
            # The owner's work is not held up by remarks every reviewer rates low. A rejection that names
            # nothing still blocks. Fresh reviewers always find another medium remark, so without an end the rounds
            # never converge: after some repairs only high findings block. The rest goes into the public record.
            repaired = int(self.state.get("repairs", {}).get(str(number), 0))
            minor = {"low"} if repaired < int(self.config.get("repairs_before_only_high_blocks", 2)) else {"low", "medium"}
            blocking = [review for review in blocking
                        if not review.get("findings")
                        or any(finding.get("severity") not in minor for finding in review["findings"])]
        if blocking:
            self.state.setdefault("rejected_revisions", {})[str(number)] = sha
            self.save()
            self.labels(number, "agent:changes-requested")
            summary = "\n\n".join(f"Reviewer {index + 1}: {public_text(review.get('summary'))}" for index, review in enumerate(reviews))
            self.comment_once(number, f"review-{sha}", f"{len(reviews)} confined reviews ran against commit `" + sha + "`. Changes are required.\n\n" + summary)
            self.log("pr_review_rejected", number=number, sha=sha, reviews=reviews)
            if trusted or self.is_agent_pull(pull):
                return self.repair_agent_pull(pull, sha, reviews)
            return True
        if self.dry_run:
            self.log("dry_run_merge", number=number, sha=sha, reviews=reviews)
            return True
        if any(review.get("verdict") != "approve" for review in reviews):
            # Whatever let this through, the record must not call it approved.
            self.record("accepted", number, sha, str(merge_meta.get("baseRefOid")), reviews)
        self.auth_preflight()
        self.run(["gh", "pr", "merge", str(number), "--repo", self.repo, "--squash", "--delete-branch", "--match-head-commit", sha])
        self.log("pr_merged", number=number, sha=sha, reviews=reviews)
        self.record("merged", number, sha, str(merge_meta.get("baseRefOid")))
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
        context = json.dumps(issue, indent=2)
        branch = f"agent/issue-{number}"
        with self.count_attempt(attempts, key), tempfile.TemporaryDirectory(prefix=f"sparecycles-issue-{number}-") as temporary:
            root = Path(temporary)
            checkout = root / "repo"
            metadata_dir = root / "git-metadata"
            self.run(["git", "clone", "--quiet", "--filter=blob:none", f"https://github.com/{self.repo}.git", str(checkout)])
            self.run(["git", "checkout", "-b", branch, "origin/main"], cwd=checkout)
            self.detach_git_metadata(checkout, metadata_dir)
            self.auth_preflight()
            self.agent_slot()
            trusted = self.owns_issue(issue)
            try:
                result = agent.build(checkout, context, trusted=trusted)
            finally:
                self.restore_git_metadata(checkout, metadata_dir)
            metadata = self.worker_changes(checkout)
            names = [entry["filename"] for entry in metadata]
            decision = classify(metadata, trusted=trusted)
            if result.get("result") != "changed" or not names:
                self.labels(number, "human-review-required", "agent:blocked")
                self.comment_once(number, f"blocked-{attempts[key]}", "The confined builder could not make a safe change: "
                                  + public_text(result.get("summary", "blocked")))
                return True
            if not decision.autonomous:
                self.labels(number, "human-review-required", "agent:blocked")
                self.comment_once(number, f"builder-risk-{attempts[key]}", "The proposed edit crossed the autonomous boundary:\n\n- "
                                  + public_risks(decision.reasons))
                return True
            if self.dry_run:
                self.log("dry_run_issue_build", number=number, files=names, result=result)
                return True
            self.run(["git", "config", "user.name", "spare-cycles-maintainer"], cwd=checkout)
            self.run(["git", "config", "user.email", "41898282+github-actions[bot]@users.noreply.github.com"], cwd=checkout)
            self.run(["git", "--literal-pathspecs", "add", "--", *names], cwd=checkout)
            self.run(["git", "commit", "-m", f"Resolve issue #{number}"], cwd=checkout)
            self.auth_preflight()
            self.run(["git", "push", "--force-with-lease", "origin", branch], cwd=checkout)
            request = str(issue.get("body", ""))[:6000]
            body = (
                f"Closes #{number}\n\n"
                f"Issue request (untrusted public text):\n\n> {request.replace(chr(10), chr(10) + '> ')}\n\n"
                f"Confined AI builder: {result.get('summary', '')}\n\n"
                "Full checks run on GitHub-hosted CI."
            )
            self.run(["gh", "pr", "create", "--repo", self.repo, "--base", "main", "--head", branch,
                      "--title", f"Resolve #{number}: {issue['title']}", "--body", body, "--label", "automation,agent:auto-merge"])
            self.labels(number, "agent:claimed")
            self.log("issue_pr_opened", number=number, branch=branch, files=names)
            return True

    def scout(self, issues: list[dict[str, Any]]) -> bool:
        """With nothing queued, find the next bug or improvement and file it for the next run."""
        today = dt.datetime.now(dt.timezone.utc).date().isoformat()
        found = self.state.setdefault("scouted", {"date": today, "count": 0})
        if found["date"] != today:
            found.update(date=today, count=0)
        if found["count"] >= int(self.config.get("max_scout_issues_per_day", 8)) or not self.agent_slots_available(1):
            return False
        # Only the owner's titles: what the scout writes is then trusted, so outsiders must not be able to steer it.
        history = self.gh_json(["issue", "list", "--state", "all", "--limit", "80", "--author", self.owner(),
                                "--json", "title,state,labels"])
        # Problem reports can be filed with the owner's login; their titles are not the owner's words.
        history = [{"title": i["title"], "state": i["state"]} for i in history
                   if "user-report" not in {label["name"] for label in i.get("labels", [])}]
        with tempfile.TemporaryDirectory(prefix="sparecycles-scout-") as temporary:
            checkout = Path(temporary) / "repo"
            self.run(["git", "clone", "--quiet", "--depth", "1", f"https://github.com/{self.repo}.git", str(checkout)])
            self.remove_git_metadata(checkout, keep_repository=False)
            self.auth_preflight()
            self.agent_slot()
            result = agent.scout(checkout, json.dumps(history))
        found["count"] += 1
        self.save()
        title, body = str(result.get("title", "")).strip()[:120], str(result.get("body", "")).strip()[:6000]
        if not result.get("found") or not title or not body or PERSONAL.search(title + "\n" + body):
            self.log("scout_nothing")
            return False
        if self.dry_run:
            self.log("dry_run_scout", title=title)
            return True
        self.auth_preflight()
        self.run(["gh", "issue", "create", "--repo", self.repo, "--title", title, "--body-file", "-",
                  "--label", "bug" if result.get("kind") == "bug" else "enhancement"], input_text=body)
        self.log("scout_filed", title=title)
        return True

    def pull_page(self, cursor: str | None) -> tuple[list[dict[str, Any]], str | None]:
        # A cursor keeps our place even when a merge removes an earlier pull from the open queue.
        query = """
        query($owner: String!, $name: String!, $after: String) {
          repository(owner: $owner, name: $name) {
            pullRequests(states: OPEN, first: 30, after: $after, orderBy: {field: CREATED_AT, direction: ASC}) {
              pageInfo { hasNextPage endCursor }
              nodes {
                number createdAt title body url headRefOid baseRefOid headRefName baseRefName isDraft isCrossRepository
                author { __typename login }
                labels(first: 100) { nodes { name } pageInfo { hasNextPage } }
              }
            }
          }
        }"""
        owner, name = self.repo.split("/")
        args = ["gh", "api", "graphql", "-f", f"query={query}", "-f", f"owner={owner}", "-f", f"name={name}"]
        if cursor:
            args.extend(["-f", f"after={cursor}"])
        page = json.loads(self.run(args))["data"]["repository"]["pullRequests"]
        pulls = page["nodes"]
        for pull in pulls:
            # Match gh pr list's distinct app identities even when an app shares the owner's login.
            author = pull.get("author") or {}
            if author.get("__typename") == "Bot":
                author["login"] = "app/" + author["login"].removesuffix("[bot]")
            labels = pull["labels"]
            # Never act on a partial set of stop labels.
            pull["labels"] = labels["nodes"] if not labels["pageInfo"]["hasNextPage"] else [{"name": "no-auto-merge"}]
        info = page["pageInfo"]
        if info["hasNextPage"] and (not info["endCursor"] or info["endCursor"] == cursor):
            raise ControllerError("open pull request cursor did not advance")
        return pulls, info["endCursor"] if info["hasNextPage"] else None

    def once(self) -> None:
        self.auth_preflight()
        self.reset_daily_cap()
        self.post_records()
        handled = 0
        maximum = int(self.config.get("max_items_per_run", 2))
        if maximum <= 0:
            self.log("run_complete", handled=0, agent_jobs=self.state.get("agent_jobs", 0))
            return
        asked = []
        has_pulls = False
        start = cursor = self.state.get("pull_cursor")
        complete = False
        try:
            for _ in range(MAX_PULL_PAGES):
                pulls, next_cursor = self.pull_page(cursor)
                for pull in sorted(pulls, key=lambda pull: (pull.get("createdAt", ""), int(pull["number"]))):
                    if script_reader.is_request(pull):
                        asked.append(pull)
                    elif pull.get("headRefName") != "automation/submitted-projects":
                        has_pulls = True
                        if handled < maximum and self.review_pr(pull):
                            handled += 1
                if handled >= maximum:
                    # The work budget may have run out midway through this page. Revisit it first.
                    break
                cursor = next_cursor
                if cursor is None:
                    break
            self.state["pull_cursor"] = cursor
            self.save()
            complete = start is None and next_cursor is None
        finally:
            # Also when a review fails or the AI account runs out: these requests have a limit of their own.
            script_reader.handle(self, asked, complete=complete)
        if handled < maximum:
            issues = self.gh_json(["issue", "list", "--state", "open", "--limit", "20",
                                   "--json", "number,title,body,url,labels,author"])
            for issue in issues:
                if handled >= maximum:
                    break
                labels = {label["name"] for label in issue.get("labels", [])}
                if self.owns_issue(issue):
                    if not labels.intersection({"agent:claimed", "agent:blocked", "agent:failed", "no-auto-merge", "question"}):
                        if self.implement_issue(issue):
                            handled += 1
                elif not labels.intersection({"agent:claimed", "human-review-required", "agent:blocked",
                                              "agent:failed", "no-auto-merge"}):
                    if "agent:ready" in labels and self.implement_issue(issue):
                        handled += 1
                    elif "agent:ready" not in labels and self.triage_issue(issue):
                        handled += 1
        if complete and not handled and not has_pulls and self.full_auto() and self.config.get("scout"):
            handled += self.scout(issues)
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
            agent.ENGINE.update(name=str(config.get("engine", "claude")), model=str(config.get("model", "")))
            controller = Controller(config, dry_run=args.dry_run)
            try:
                agent.preflight()
                if agent.ENGINE["name"] == "codex":
                    controller.log("codex_preflight_ok", profiles=["read-only", "editing"])
                controller.once()
            except agent.UsageLimit:
                controller.log("out_of_usage")
        return 0
    except AuthError as error:
        print(f"AUTHENTICATION BLOCKED: {error}", file=sys.stderr)
        return 20
    except (ControllerError, agent.AgentError, subprocess.TimeoutExpired) as error:
        print(f"MAINTAINER FAILED: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
