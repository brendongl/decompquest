#!/usr/bin/env python3
"""Classify a pull request diff without executing contributor code."""

from __future__ import annotations

import argparse
import json
from pathlib import PurePosixPath


HIGH_RISK_PREFIXES = (
    ".github/",
    "internal/",
    "maintainer/",
    "relay/",
    "scanner/",
    "service/",
    "tools/",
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
    "registry/pins.json",
    "app/pins.go",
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


def classify(files: list[str]) -> dict[str, object]:
    reasons: list[str] = []
    routine_code = False
    for name in files:
        path = PurePosixPath(name)
        if name in HIGH_RISK_FILES or name.startswith(HIGH_RISK_PREFIXES):
            reasons.append(f"protected path: {name}")
        if name.startswith(ROUTINE_CODE_PREFIXES):
            routine_code = True
        if path.suffix.lower() in BINARY_SUFFIXES:
            reasons.append(f"binary or archive: {name}")
    return {
        "risk": "human-review-required" if reasons else ("routine-code" if routine_code else "documentation"),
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
