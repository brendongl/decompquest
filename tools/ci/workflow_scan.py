#!/usr/bin/env python3
"""Reject unsafe GitHub Actions triggers, runners and floating action refs."""

from __future__ import annotations

import re
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
WORKFLOWS = ROOT / ".github/workflows"
FORBIDDEN_TRIGGER = "pull_request" + "_target"
SELF_HOSTED = "self" + "-hosted"
USE = re.compile(r"^\s*-\s*uses:\s*([^#\s]+)", re.MULTILINE)
PINNED = re.compile(r"^[^@\s]+@[0-9a-f]{40}$")


def main() -> int:
    failures: list[str] = []
    for path in sorted(WORKFLOWS.glob("*.y*ml")):
        text = path.read_text(encoding="utf-8")
        if FORBIDDEN_TRIGGER in text:
            failures.append(f"{path.name}: forbidden privileged pull-request trigger")
        if re.search(r"runs-on\s*:.*" + re.escape(SELF_HOSTED), text):
            failures.append(f"{path.name}: contributor workflows must not use a self-hosted runner")
        for reference in USE.findall(text):
            if reference.startswith("./"):
                continue
            if not PINNED.fullmatch(reference):
                failures.append(f"{path.name}: action is not pinned to a full commit: {reference}")
    if failures:
        print("Workflow policy failed:", file=sys.stderr)
        for failure in failures:
            print(f"- {failure}", file=sys.stderr)
        return 1
    print("Workflow policy passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
