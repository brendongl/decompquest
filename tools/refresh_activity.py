#!/usr/bin/env python3
"""Refresh only code-push dates from GitHub; never change project eligibility.

Requires an authenticated gh CLI. All lookups must succeed before either catalogue
is written, so a rate limit cannot silently erase known activity metadata.
"""
import concurrent.futures
import datetime
import json
from pathlib import Path
import re
import subprocess


def pushed_at(repo):
    if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repo):
        raise ValueError("Invalid repository name")
    result = subprocess.run(["gh", "api", f"repos/{repo}", "--jq", ".pushed_at"],
                            check=True, capture_output=True, text=True, timeout=30)
    value = result.stdout.strip()
    if value and value != "null":
        datetime.datetime.strptime(value, "%Y-%m-%dT%H:%M:%SZ")
        return value
    return None


def main():
    root = Path(__file__).resolve().parent.parent
    paths = [root / "registry/projects.json", root / "app/projects.json"]
    if paths[0].read_bytes() != paths[1].read_bytes():
        raise SystemExit("Catalogues differ; reconcile them before refreshing activity.")
    projects = json.loads(paths[0].read_text())
    repos = sorted({p["repo"] for p in projects})
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
        dates = dict(zip(repos, pool.map(pushed_at, repos)))
    for project in projects:
        if dates[project["repo"]]:
            project["lastActivity"] = dates[project["repo"]]
        else:
            project.pop("lastActivity", None)
    text = json.dumps(projects, indent=2, ensure_ascii=False) + "\n"
    for path in paths:
        path.write_text(text)
    print(f"Refreshed {len(projects)} projects from {len(repos)} repositories; no eligibility changed.")


if __name__ == "__main__":
    main()
