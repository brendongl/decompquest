"""Deterministic policy used before any autonomous pull-request action."""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import PurePosixPath
import re


PROTECTED_PREFIXES = (
    ".github/",
    "internal/",
    "maintainer/",
    "relay/",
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


# What still stops the owner's own work: things no reviewer can inspect.
UNINSPECTABLE = ("unsafe path", "unsafe repository", "binary or archive", "uninspectable")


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
