#!/usr/bin/env python3
"""Merge the hourly listing pull request when the fixed rules allow it. Otherwise say why and leave it open.

  AUTO_LISTING=on GITHUB_TOKEN=… listing_merge.py --repo OWNER/NAME --again FOLDER

Run from a checkout of main: this file and registry_merge.py next to it are the judge, and neither is ever taken from
the pull request, whose files are only read. FOLDER holds the five files as a second, separate run wrote them.

The switch: automatic merging happens only while AUTO_LISTING is exactly "on". The workflow fills it from the
repository variable of that name each time it runs. The label "no-auto-merge" on the pull request stops that one.
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))
import registry_merge  # noqa: E402
from hub import BOT, PERSON, REQUIRED_CHECK, STOP, Hub, HubError  # noqa: E402

BRANCH = "automation/submitted-projects"
STATUS = "<!-- decompquest-listing-status -->"
RECORD = "<!-- decompquest-listing-record -->"
RULES = {  # what registry_merge.py checked, in words. "stops" or "same" says which of the two ways it took.
    "judge-from-main": "The check ran from the main branch, not from this pull request.",
    "only-job-files": "Only the listing job's own five files changed.",
    "only-allowed-projects": "Only submitted projects changed; for others just the checked commit moved.",
    "checked-code": "Nobody is asked to build code whose scripts were not checked.",
    "required-checks": f"\"{REQUIRED_CHECK}\" passed for exactly this commit.",
    "stops": "The change only stops or lowers something.",
    "same": "A second, separate run wrote the same files.",
}


class Wait(Exception):
    """Not merged, and nobody is needed: the next run tries again."""


class Refuse(Exception):
    """Not merged; a person has to look."""


def require_passed(state: str) -> None:
    if state != "passed":
        raise (Refuse if state == "failed" else Wait)(f"\"{REQUIRED_CHECK}\" is {state}")


def git(root: Path, *arguments: str) -> str:
    done = subprocess.run(["git", "-C", str(root), *arguments], capture_output=True, check=False)
    if done.returncode:
        raise Refuse(f"git {arguments[0]} failed")
    return done.stdout.decode("utf-8", "surrogateescape")


def ready(hub: Hub, main: str, expected: tuple[int, str] | None = None) -> dict[str, Any]:
    """The pull request as it is right now, or why it must not be merged."""
    if hub.main() != main:
        raise Wait("main moved on while the check ran")
    pull = hub.pull_for(BRANCH)
    if pull is None or pull["state"] != "open":
        raise Wait("there is no open listing pull request")
    labels = {label["name"] for label in pull["labels"]}
    head = pull["head"]
    if (head.get("repo") or {}).get("full_name", "").lower() != hub.repo.lower() or head["ref"] != BRANCH or pull["user"]["login"] != BOT:
        raise Refuse("this pull request was not opened by the listing job")
    if pull["base"]["ref"] != "main" or pull["draft"]:
        raise Refuse("it is a draft or does not go to main")
    if STOP in labels:
        raise Refuse(f"somebody put the label \"{STOP}\" on it")
    if pull["base"]["sha"] != main:
        raise Wait("main moved on while the check ran")
    if expected is not None and (pull["number"], head["sha"]) != expected:
        raise Wait("the pull request changed while its checks ran")
    return pull


def compare(root: Path, main: str, head: str, again: Path) -> dict[str, Any]:
    """Judge the pull request's exact commit against main, both read from git."""
    git(root, "fetch", "--quiet", "--no-tags", "origin", head)
    if git(root, "merge-base", main, head).strip() != main:
        raise Wait("the pull request is not based on the newest main")
    changed = []
    for entry in git(root, "diff", "--raw", "--no-renames", "--no-abbrev", "-z", main, head).split("\0:"):
        if not entry.strip("\0"):
            continue
        what, name = entry.strip("\0").lstrip(":").split("\0", 1)
        old, new, _, _, status = what.split()
        changed.append(name)
        if name in registry_merge.FILES and (status, old, new) != ("M", "100644", "100644"):
            raise Refuse(f"{ascii(name)} is no longer an ordinary file")
    if not changed:
        raise Wait("the pull request changes nothing")
    other = sorted(set(changed) - set(registry_merge.FILES))
    if other:
        raise Refuse("it also changes " + ", ".join(ascii(name) for name in other[:5]))
    with tempfile.TemporaryDirectory() as temporary:
        folders = {}
        for name, commit in {"base": main, "head": head, "again": main}.items():
            folders[name] = Path(temporary) / name
            for file in (*registry_merge.FILES, registry_merge.REVIEWED):
                target = folders[name] / file
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_text(git(root, "show", f"{commit}:{file}"), encoding="utf-8", errors="surrogateescape")
        for file in registry_merge.FILES:
            source = again / file
            if not source.is_file() or source.is_symlink():
                raise Refuse(f"the second run left no {file}")
            shutil.copyfile(source, folders["again"] / file)
        try:
            return registry_merge.check(folders["base"], folders["head"], folders["again"], changed)
        except (OSError, ValueError, KeyError, TypeError, AttributeError) as error:
            raise Refuse(f"the files could not be read ({type(error).__name__})") from error


def record(pull: int, head: str, base: str, rules: list[str]) -> str:
    """maintainer/README.md, "Public record", describes this format."""
    data = {"v": 1, "event": "listed", "pull": pull, "head": head, "base": base,
            "at": dt.datetime.now(dt.timezone.utc).isoformat(timespec="seconds"), "rules": rules}
    return (f"Merged by the listing job at commit `{head}`.\n"
            f"<!-- decompquest-record {json.dumps(data, separators=(',', ':'))} -->\n\n"
            "No person looked at this change. It passed these fixed rules:\n\n"
            + "\n".join(f"- {RULES[rule]}" for rule in rules)
            + f"\n\nBase commit: `{base}`. The rules are in `tools/ci/registry_merge.py`.")


def run(hub: Hub, root: Path, again: Path, switch: str, minutes: float, pause: float = 20) -> str:
    main = git(root, "rev-parse", "HEAD").strip()
    pull: dict[str, Any] | None = None
    try:
        pull = ready(hub, main)
        number, head = pull["number"], pull["head"]["sha"]
        if not re.fullmatch(r"[0-9a-f]{40}", head):
            raise Refuse("its commit could not be read")
        verdict = compare(root, main, head, again)
        hub.clear_stale_success(head)
        hub.start_checks(BRANCH, head)
        if not verdict["safe"]:
            raise Refuse("; ".join(str(problem) for problem in verdict["problems"][:8]))
        if switch != "on":
            hub.drop_label(number, PERSON)
            hub.say(number, STATUS, "The fixed rules allow this change, but automatic merging is switched off "
                                    "(repository variable `AUTO_LISTING`). A person can merge it.")
            return "off"
        require_passed(hub.wait_for_checks(head, minutes, pause))
        # Everything again, right before the merge: minutes have passed.
        ready(hub, main, (number, head))
        rules = ["judge-from-main", "only-job-files", "only-allowed-projects", "checked-code", "required-checks",
                 "stops" if verdict["stops_only"] else "same"]
        # The public record comes first: a merge nobody can read about must not happen.
        comment = hub.say(number, RECORD, record(number, head, main, rules))
        reporting = False
        try:
            # A newer run for the same commit may have started while we wrote the record.
            require_passed(hub.check_state(head))
            reporting = True  # Even a lost response can leave a public success.
            hub.count_checks(head)
            require_passed(hub.check_state(head))
            ready(hub, main, (number, head))
            try:
                done = hub.call("PUT", f"pulls/{number}/merge", {
                    "merge_method": "squash", "sha": head, "commit_title": f"Update submitted projects (#{number})",
                    "commit_message": "Merged by the listing job after its fixed checks passed."})
                merged = bool(done.get("merged"))
            except HubError as error:
                merged, done = bool(hub.get(f"pulls/{number}").get("merged")), {"message": str(error)}
            if not merged:
                raise Refuse(f"GitHub did not accept the merge ({done.get('message', 'no reason given')})")
        except (Wait, Refuse, HubError) as reason:
            try:
                if reporting:
                    hub.withdraw_checks(head)
            finally:
                hub.call("PATCH", f"issues/comments/{comment}", {
                    "body": f"Not merged at commit `{head}` because {reason}.\n\n{RECORD}\n"})
            raise
        hub.drop_label(number, PERSON)
        return "merged"
    except Wait as reason:
        if pull:
            hub.say(pull["number"], STATUS, f"Not merged yet: {reason}. The next hourly run tries again.")
        print(f"waiting: {reason}")
        return "waiting"
    except (Refuse, HubError) as reason:
        print(f"a person is needed: {reason}")
        if pull is None:
            pull = hub.pull_for(BRANCH)
        if pull:
            hub.add_labels(pull["number"], PERSON)
            hub.say(pull["number"], STATUS, f"Not merged automatically: {reason}.\n\nA person has to look at it. "
                                            "It stays open, and the next hourly run checks it again.")
        return "refused"


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--repo", required=True)
    parser.add_argument("--again", type=Path, required=True)
    parser.add_argument("--minutes", type=float, default=40)
    args = parser.parse_args()
    root = Path(__file__).resolve().parents[2]
    hub = Hub(args.repo, os.environ["GITHUB_TOKEN"])
    try:
        result = run(hub, root, args.again.resolve(), os.environ.get("AUTO_LISTING", ""), args.minutes)
    except HubError as error:
        print(f"nothing was merged: {error}")
        return 1
    print(f"result: {result}")
    if os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as summary:
            summary.write(f"Listing pull request: {result}\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
