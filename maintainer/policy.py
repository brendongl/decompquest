"""Deterministic policy used before any autonomous pull-request action."""

from __future__ import annotations

from dataclasses import dataclass
import json
from pathlib import PurePosixPath
import re
import unicodedata


PROTECTED_PREFIXES = (
    ".github/",
    "internal/",
    "maintainer/",
    "relay/",
    "scanner/",
    "service/",
    "tools/",
)
PROTECTED_FILES = {
    ".gitignore",
    ".gitattributes",
    ".gitmodules",
    "AGENTS.md",
    "CODE_OF_CONDUCT.md",
    "CONTRIBUTING.md",
    "Dockerfile",
    "LICENSE",
    "SECURITY.md",
    "SPEC.md",
    "TASKS.md",
    "go.mod",
    "go.sum",
    "app/api.go",
    "app/decompdecomp.go",
    "app/library_setup.go",
    "app/project.go",
    "registry/projects.json",
    "webui/static/handin.js",
    "webui/static/report.js",
    "app/adapters.go",
    "app/handin_team.go",
    "app/projects.json",
    "registry/submissions.json",
    "app/pins.go",
    "registry/pins.json",
    "app/confine.go",
    "app/confine_run.go",
    "app/config.go",
    "app/handin.go",
    "app/handin_api.go",
    "app/handin_choice.go",
    "app/handin_ledger.go",
    "app/handin_open.go",
    "app/handin_policy.go",
    "registry/launch.json",
    "registry/registry.go",
    "app/main.go",
    "app/providers.go",
    "app/pypackages.go",
    "app/remote.go",
    "app/report_stats.go",
    "app/report_api.go",
    "app/system.go",
    "app/tools.go",
    "app/trees.go",
    "app/worker.go",
}
ROUTINE_CODE_PREFIXES = ("app/", "registry/", "scanner/", "webui/")
BINARY_SUFFIXES = {
    ".7z", ".bin", ".dll", ".dol", ".dylib", ".exe", ".gcm", ".iso", ".jar", ".rar", ".so", ".zip"
}
SENSITIVE_ADDITION = re.compile(
    r"https?://|\b(?:Authorization|api[_-]?key|password|secret|token)\b|"
    r"\b(?:exec[.]Command|os/exec|syscall[.]|net[.]Dial|WebSocket|EventSource|sendBeacon)\b",
    re.IGNORECASE,
)


@dataclass(frozen=True)
class Decision:
    risk: str
    reasons: tuple[str, ...]

    @property
    def autonomous(self) -> bool:
        return self.risk != "human-review-required"

    @property
    def review_count(self) -> int:
        return 3 if self.risk == "routine-code" else 2


# Build scripts that may run on users' computers are approved here. Only the owner's own hand on the merge button is an
# approval, so no automation merges a change of this file, whoever wrote it and whatever the labels or settings say.
OWNER_ONLY = frozenset({"internal/projcheck/reviewed.json"})

# What still stops the owner's own work: things no reviewer can inspect, and approvals only the owner can give.
UNINSPECTABLE = ("only the owner", "unsafe path", "unsafe repository", "binary or archive", "uninspectable")


def classify(files: list[dict[str, object]] | list[str], *, trusted: bool = False) -> Decision:
    """Classify only metadata; never open or execute contributor files here.

    ``trusted`` is work that came from the owner's own account in full-auto mode. Protected paths and new
    capabilities are then reviewed like other code instead of waiting for a person.
    """
    reasons: set[str] = set()
    routine_code = False
    for entry in files:
        if isinstance(entry, str):
            name = entry
            size = 0
            status = "modified"
        else:
            name = str(entry.get("filename", ""))
            size = int(entry.get("changes", 0) or 0)
            status = str(entry.get("status", ""))
            additions = int(entry.get("additions", 0) or 0)
            deletions = int(entry.get("deletions", 0) or 0)
        if isinstance(entry, str):
            additions = 0
            deletions = 0
        if not name or name.startswith("/") or ".." in PurePosixPath(name).parts:
            reasons.add(f"unsafe path: {name or '<empty>'}")
            continue
        if name in OWNER_ONLY:
            reasons.add(f"only the owner can approve build scripts: {name}")
        if name in PROTECTED_FILES or name.startswith(PROTECTED_PREFIXES):
            reasons.add(f"protected path: {name}")
        if name.startswith(ROUTINE_CODE_PREFIXES):
            routine_code = True
            if not isinstance(entry, str) and "patch" in entry and entry.get("patch") is None:
                reasons.add(f"uninspectable code patch: {name}")
            if not isinstance(entry, str) and isinstance(entry.get("patch"), str):
                added = "\n".join(
                    line[1:] for line in str(entry["patch"]).splitlines()
                    if line.startswith("+") and not line.startswith("+++")
                )
                if SENSITIVE_ADDITION.search(added):
                    reasons.add(f"new sensitive capability: {name}")
        if PurePosixPath(name).suffix.lower() in BINARY_SUFFIXES:
            reasons.add(f"binary or archive: {name}")
        if size > 5000:
            reasons.add(f"large change: {name}")
        if status == "renamed":
            reasons.add(f"rename: {name}")
        if status == "removed" and (name.endswith("_test.go") or "/test" in name or name.startswith("test")):
            reasons.add(f"test removal: {name}")
        if (name.endswith("_test.go") or "/test" in name or name.startswith("test")) and deletions > additions:
            reasons.add(f"test weakening risk: {name}")
        if status in {"symlink", "submodule", "truncated-tree"}:
            reasons.add(f"unsafe repository object ({status}): {name}")
        if not isinstance(entry, str) and str(entry.get("git_mode", "")) in {"120000", "160000"}:
            reasons.add(f"unsafe repository mode: {name}")
    if trusted:
        reasons = {reason for reason in reasons if reason.startswith(UNINSPECTABLE)}
        routine_code = routine_code or any(
            not str(entry if isinstance(entry, str) else entry.get("filename", "")).endswith(".md") for entry in files
        )
    risk = "human-review-required" if reasons else ("routine-code" if routine_code else "documentation")
    return Decision(risk, tuple(sorted(reasons)))


# Public record of approvals and merges. README.md, "Public record", describes the format for tools that count it.
# The marker is always the second line, under a fixed sentence: other controller comments quote text that outsiders
# can influence, so a marker anywhere else in a comment proves nothing.
RECORD = re.compile(
    r"\A(?:\d confined reviews ran against commit `[0-9a-f]{40}`\. (?:Approved|Accepted with open remarks)\.|"
    r"Merged by the agent controller at commit `[0-9a-f]{40}`\.|"
    r"Updated this branch with main at commit `[0-9a-f]{40}`\.)\n"
    r"<!-- decompquest-record (\{[^\n]*\}) -->(?:\n|\Z)"
)
REVIEW_ROLES = ("correctness", "security", "tests")  # the order review_pr() runs them in
WITHHELD = "Reason not shown: it mentioned something that does not belong in a public comment."
CHECKOUT = re.compile(r"[^\s'\"`(\[]*/sparecycles-[\w-]+/repo/?")
NOT_PUBLIC = re.compile(
    r"(?<![\w.-])/(?:home|Users|root|tmp|var|run|mnt|media|opt|etc|srv|private)/|(?<!\S)~/|\b[a-z]:\\|"
    r"[\w.+-]+@[\w-]+\.\w|\b(?:\d{1,3}\.){3}\d{1,3}\b|"
    r"\b(?:gh[opsur]_|github_pat_|sk-|xox[a-z]-|AKIA|eyJ)[\w-]{8}|PRIVATE KEY|\bBearer\s+\S{8}|"
    r"(?:password|passwd|secret|token|api[ _-]?key)[\"']?\s*[:=]\s*\S|"
    r"pull-request reviewer|untrusted pull-request|reviewer focus:|</?pull_request>",
    re.IGNORECASE,
)


def public_reason(text: object, private: tuple[str, ...] = ()) -> str:
    """A reviewer's first two sentences as inert code text. Reviewers quote contributors, so nothing is trusted.

    GitHub makes no mention, issue reference, link or HTML out of a code span. A reason that looks private is
    dropped whole rather than patched up.
    """
    kept = []
    for character in str(text or "")[:2000]:  # far more than is shown, and a bound on the pattern work
        category = unicodedata.category(character)
        if category in {"Cc", "Zl", "Zp"}:
            kept.append(" ")
        elif not category.startswith("C"):  # invisible characters could hide a name from the checks below
            kept.append(character)
    plain = " ".join(CHECKOUT.sub("", "".join(kept)).split())
    plain = " ".join(re.split(r"(?<=[.!?]) ", plain)[:2])
    if not plain:
        return "No reason was given."
    if NOT_PUBLIC.search(plain) or any(
        re.search(rf"(?<!\w){re.escape(name)}(?!\w)", plain, re.IGNORECASE) for name in private if len(name) > 2
    ):
        return WITHHELD
    plain = re.sub(r"\b[a-z][a-z0-9+.-]*://\S+|\bwww\.\S+", "(link)", plain, flags=re.IGNORECASE)
    plain = plain.replace("@", "(at)").replace("`", "'")
    return "`" + (plain if len(plain) <= 280 else plain[:279].rstrip() + "…") + "`"


def record_comment(event: str, number: int, head: str, base: str, *, at: str, engine: str = "",
                   reviews: list[dict[str, object]] | None = None, private: tuple[str, ...] = (),
                   previous: str = "") -> str:
    """The public comment for a review round, branch update or finished merge.

    A round is "approved" when every reviewer approved, and "accepted" when it goes ahead although one did not.
    """
    if event not in {"approved", "accepted", "merged", "conflict_resolved"} or not all(
            re.fullmatch(r"[0-9a-f]{40}", sha) for sha in (head, base)):
        raise ValueError("a public record needs a known event and two exact commits")
    record: dict[str, object] = {"v": 1, "event": event, "pull": number, "head": head, "base": base, "at": at}
    if event == "conflict_resolved":
        if not re.fullmatch(r"[0-9a-f]{40}", previous):
            raise ValueError("a branch update needs the previous head")
        record["previous"] = previous
        title = f"Updated this branch with main at commit `{head}`."
        text = f"The controller automatically merged main (`{base}`) into the previous head (`{previous}`)."
    elif event == "merged":
        title = f"Merged by the agent controller at commit `{head}`."
        text = f"Base commit: `{base}`. The automation made this merge, using the account that posted this comment."
    else:
        reviews = reviews or []
        verdicts = ["approve" if review.get("verdict") == "approve" else "request_changes" for review in reviews]
        if not reviews or (event == "approved") != all(verdict == "approve" for verdict in verdicts):
            raise ValueError("a round is recorded as approved if, and only if, every reviewer approved")
        engine = "codex" if engine == "codex" else "claude"  # the same rule as agent.run_agent()
        roles = REVIEW_ROLES[:len(reviews)]
        record["reviewers"] = [{"role": role, "engine": engine, "verdict": verdict}
                               for role, verdict in zip(roles, verdicts, strict=True)]
        result = "Approved" if event == "approved" else "Accepted with open remarks"
        title = f"{len(reviews)} confined reviews ran against commit `{head}`. {result}."
        text = (f"Base commit: `{base}`. Each review was a separate AI session. Reasons are shortened.\n\n" + "\n".join(
            f"- **{role.capitalize()}** ({engine.capitalize()}), "
            f"{'approved' if verdict == 'approve' else 'asked for changes'}: {public_reason(review.get('summary'), private)}"
            for role, verdict, review in zip(roles, verdicts, reviews, strict=True)))
    return f"{title}\n<!-- decompquest-record {json.dumps(record, separators=(',', ':'))} -->\n\n{text}\n"


def record_id(body: str) -> tuple[object, ...] | None:
    """What a comment records, or None. The caller must check who wrote the comment."""
    found = RECORD.match(body.replace("\r\n", "\n"))
    try:
        record = json.loads(found.group(1)) if found else None
    except ValueError:
        return None
    return tuple(record.get(key) for key in ("event", "pull", "head", "base")) if record else None
