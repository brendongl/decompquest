"""Deterministic policy used before any autonomous pull-request action."""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import PurePosixPath


PROTECTED_PREFIXES = (
    ".github/",
    "app/",
    "internal/",
    "maintainer/",
    "registry/",
    "relay/",
    "scanner/",
    "tools/",
    "webui/",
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
}
BINARY_SUFFIXES = {
    ".7z", ".bin", ".dll", ".dol", ".dylib", ".exe", ".gcm", ".iso", ".jar", ".rar", ".so", ".zip"
}


@dataclass(frozen=True)
class Decision:
    risk: str
    reasons: tuple[str, ...]

    @property
    def autonomous(self) -> bool:
        return self.risk == "low"


def classify(files: list[dict[str, object]] | list[str]) -> Decision:
    """Classify only metadata; never open or execute contributor files here."""
    reasons: set[str] = set()
    for entry in files:
        if isinstance(entry, str):
            name = entry
            size = 0
            status = "modified"
        else:
            name = str(entry.get("filename", ""))
            size = int(entry.get("changes", 0) or 0)
            status = str(entry.get("status", ""))
        if not name or name.startswith("/") or ".." in PurePosixPath(name).parts:
            reasons.add(f"unsafe path: {name or '<empty>'}")
            continue
        if name in PROTECTED_FILES or name.startswith(PROTECTED_PREFIXES):
            reasons.add(f"protected path: {name}")
        if PurePosixPath(name).suffix.lower() in BINARY_SUFFIXES:
            reasons.add(f"binary or archive: {name}")
        if size > 5000:
            reasons.add(f"large change: {name}")
        if status == "renamed":
            reasons.add(f"rename: {name}")
        if status in {"symlink", "submodule", "truncated-tree"}:
            reasons.add(f"unsafe repository object ({status}): {name}")
        if not isinstance(entry, str) and str(entry.get("git_mode", "")) in {"120000", "160000"}:
            reasons.add(f"unsafe repository mode: {name}")
    return Decision("human-review-required" if reasons else "low", tuple(sorted(reasons)))
