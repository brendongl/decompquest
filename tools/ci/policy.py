#!/usr/bin/env python3
"""Classify a pull request diff without executing contributor code."""

from __future__ import annotations

import argparse
import json
from pathlib import PurePosixPath


HIGH_RISK_PREFIXES = (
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
HIGH_RISK_FILES = {
    "AGENTS.md",
    ".gitignore",
    ".gitattributes",
    ".gitmodules",
    "CONTRIBUTING.md",
    "SECURITY.md",
    "SPEC.md",
    "TASKS.md",
    "Dockerfile",
    "go.mod",
    "go.sum",
}
BINARY_SUFFIXES = {
    ".7z", ".bin", ".dll", ".dol", ".dylib", ".exe", ".gcm", ".iso", ".jar", ".rar", ".so", ".zip"
}


def classify(files: list[str]) -> dict[str, object]:
    reasons: list[str] = []
    for name in files:
        path = PurePosixPath(name)
        if name in HIGH_RISK_FILES or name.startswith(HIGH_RISK_PREFIXES):
            reasons.append(f"protected path: {name}")
        if path.suffix.lower() in BINARY_SUFFIXES:
            reasons.append(f"binary or archive: {name}")
    return {
        "risk": "human-review-required" if reasons else "low",
        "reasons": sorted(set(reasons)),
        "files": files,
    }


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("files", nargs="*")
    args = parser.parse_args()
    print(json.dumps(classify(args.files), sort_keys=True))


if __name__ == "__main__":
    main()
