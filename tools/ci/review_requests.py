#!/usr/bin/env python3
"""Ask the owner about build scripts that the fixed rules cannot allow.

  GITHUB_TOKEN=… review_requests.py check-approvals --repo OWNER/NAME
  GITHUB_TOKEN=… review_requests.py refresh --repo OWNER/NAME

One pull request per waiting project, five at most. It adds exactly one approval to internal/projcheck/reviewed.json.
The owner merging it is the approval. The owner closing it is a refusal: the same scripts are never asked about again.
Nothing here merges anything. "check-approvals" stops the listing job when somebody else merged an approval.

The facts in the request come from script_facts.py. An AI may add its reading later (maintainer/scripts.py); it can
only write between the two marks, and nothing depends on it.
"""

from __future__ import annotations

import argparse
import base64
import datetime as dt
import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
import time
import unicodedata
from collections import Counter
from pathlib import Path
from typing import Any, Callable

sys.path.insert(0, str(Path(__file__).resolve().parent))
import script_facts  # noqa: E402
from hub import BOT, PERSON, REQUEST_SUCCESS, STOP, Hub, HubError  # noqa: E402
from registry_merge import COMMIT, REPO, REVIEWED, START  # noqa: E402

MOST_OPEN = 5
PREFIX = "review/"
README_BRANCH = "automation/team-readmes"
CHANGED = "The build scripts changed."  # scanner/pins.go: the only reason an approval of scripts can lift
AI_START, AI_END = "<!-- decompquest-ai:start -->", "<!-- decompquest-ai:end -->"
AI_WAITING = "_No AI has read them yet. If this still stands here in an hour, none was available. The facts above do not need it._"
HASH = re.compile(r"[0-9a-f]{64}")
READ_FILES, READ_BYTES = 60, 300_000  # what the AI is given at most

Collector = Callable[[dict[str, Any], Path], dict[str, Any]]


def load(root: Path, name: str) -> Any:
    return json.loads((root / name).read_text(encoding="utf-8"))


def branch_of(repo: str, scripts: str) -> str:
    return PREFIX + re.sub(r"[^a-z0-9._-]", "-", repo.lower().replace("/", "--")).strip(".-") + "-" + scripts[:16]


def waiting(root: Path) -> list[dict[str, Any]]:
    """Every project whose scripts wait for a person, oldest first. Nobody works on a finished game, so those do not ask."""
    found: dict[str, dict[str, Any]] = {}
    approved = {str(row["repo"]).lower(): row["scripts"] for row in load(root, REVIEWED)["projects"]}
    entries = {str(row["repo"]).lower(): row for row in load(root, "registry/projects.json")}

    def want(repo: str, scripts: str, entry: dict[str, Any] | None, before: str, start: bool) -> None:
        key = repo.lower()
        if REPO.fullmatch(repo) and HASH.fullmatch(scripts or "") and approved.get(key) != scripts and entry and not entry.get("finished") and key not in found:
            found[key] = {"repo": repo, "scripts": scripts, "version": str(entry.get("version", "")), "game": str(entry.get("game", "")),
                          "console": str(entry.get("console", "")), "percent": entry.get("progressPct"),
                          "before": before if COMMIT.fullmatch(before or "") else "", "start": start}
    for sub in load(root, "registry/submissions.json")["projects"]:
        approval = sub.get("approval") or {}
        if sub.get("state") == "listed" and sub.get("held"):
            want(sub["repo"], sub.get("scripts", ""), sub.get("project"), approval.get("commit", ""), approval.get("how") == START)
        elif sub.get("state") == "checking" and str(sub.get("reason", "")).startswith("Being checked.") and not approval:
            want(sub["repo"], sub.get("scripts", ""), sub.get("project"), "", False)
    for row in load(root, "registry/pins.json")["projects"]:
        entry = entries.get(str(row["repo"]).lower())
        if row.get("held") == CHANGED and entry and entry.get("supported"):
            want(row["repo"], row.get("waiting", ""), entry, row["commit"], row["how"] == START)
    for one in found.values():
        done = subprocess.run(["git", "-C", str(root), "log", "--reverse", "--format=%cI", f"-S{one['scripts']}", "--",
                               "registry/pins.json", "registry/submissions.json"], capture_output=True, text=True, check=True)
        first = (done.stdout.split() or [""])[0]
        one["since"] = dt.datetime.fromisoformat(first).astimezone(dt.timezone.utc).isoformat() if first else "9999"
    return sorted(found.values(), key=lambda one: (one["since"], one["repo"].lower()))


# ---- the text of a request ----

def quiet(text: object, most: int = 160) -> str:
    """A stranger's text as inert code: GitHub makes no link, mention, picture or comment mark out of it."""
    kept = "".join(" " if unicodedata.category(c) in {"Cc", "Zl", "Zp"} else c for c in str(text)[:4000]
                   if unicodedata.category(c)[0] != "C" or unicodedata.category(c) == "Cc")
    kept = " ".join(kept.replace("`", "'").replace("<!--", "<! --").replace("-->", "-- >").split())
    return f"`{kept if len(kept) <= most else kept[:most - 1] + '…'}`" if kept else "`?`"


def bullets(facts: list[tuple[str, str]], most: int) -> list[str]:
    places: dict[str, list[str]] = {}
    for what, where in facts:
        places.setdefault(what, []).append(where)
    lines = []
    for what, where in list(places.items())[:most]:
        more = f" and {len(where) - 1} more {'place' if len(where) == 2 else 'places'}" if len(where) > 1 else ""
        lines.append(f"- {quiet(what)} in {quiet(where[0], 90)}{more}")
    if len(places) > most:
        lines.append(f"- **{len(places) - most} more are not shown here.** Do not decide from this list alone.")
    return lines or ["- Nothing found."]


TITLES = {
    "addresses": "Internet addresses in the scripts (they may download from there)",
    "programs": "Programs they start",
    "outside": "Reads or writes outside the project's own folder",
    "hidden": "Ways to run code that cannot be seen in the file",
    "talks": "Text that speaks to a reviewer or an AI (build scripts normally have none)",
    "unread": "Files these rules could not read",
    "binaries": "Finished programs and archives in the repository (nobody can read what they do)",
}
SHORT = {"addresses": "internet addresses", "programs": "programs", "outside": "places outside the folder", "hidden": "ways to run unseen code",
         "talks": "texts aimed at a reader", "unread": "unreadable files", "binaries": "programs or archives"}


def content(info: dict[str, Any], folder: Path, side: str) -> dict[str, bytes | None]:
    return {row["path"]: (folder / side / str(number)).read_bytes() if row["saved"] else None
            for number, row in enumerate(info.get(side) or [])}


def all_facts(files: dict[str, bytes | None], rows: list[dict[str, Any]]) -> dict[str, list[tuple[str, str]]]:
    found = script_facts.facts(files.items())
    size = {row["path"]: row["size"] for row in rows}
    found["binaries"] = [(f"{path} ({max(1, size[path] // 1024)} KB)", path)
                         for path, _ in script_facts.binaries((path, size[path], text) for path, text in files.items())]
    return found


def place(fact: tuple[str, str]) -> tuple[str, str]:
    return fact[0], re.sub(r":\d+$", "", fact[1])


def newer(now: list[tuple[str, str]], known: Counter) -> list[tuple[str, str]]:
    """What was not there before. The same thing in another file, or more often in the same one, is new: line numbers
    move, but nothing hides behind an old finding."""
    count = Counter(map(place, now))
    return [fact for fact in now if count[place(fact)] > known[place(fact)]]


def describe(one: dict[str, Any], info: dict[str, Any], folder: Path) -> tuple[str, str]:
    """Title and body. Everything above the AI part is made by fixed rules."""
    new, old = content(info, folder, "new"), content(info, folder, "old")
    now, then = all_facts(new, info["new"]), all_facts(old, info.get("old") or [])
    used = script_facts.reach({path: text for path, text in new.items() if text is not None})
    known = {kind: Counter(map(place, list_)) for kind, list_ in then.items()}
    changed = sorted(path for path in new if path not in old or info_sha(info, "new", path) != info_sha(info, "old", path))
    gone = sorted(set(old) - set(new))
    before = one["before"]
    game = quiet(one["game"] or info["game"], 60)
    link = f"https://github.com/{info['repo']}"

    def where_used(fact: tuple[str, str]) -> bool:
        return re.sub(r":\d+$", "", fact[1]) in used

    def text(most: int) -> str:
        fresh = {kind: newer(now[kind], known[kind]) for kind in TITLES}
        counts = [f"**{len({what for what, _ in fresh[kind]})}** {SHORT[kind]}" for kind in TITLES if fresh[kind]]
        lines = [
            f"**Should DecompQuest run these build scripts on its users' computers?** The project is {game} by {quiet(info['repo'].split('/')[0], 40)}.", "",
            "- **Yes:** merge this request. If the button is grey, the request is being tested or brought up to date; try again in an hour or two.",
            "- **No:** close this request. These same scripts are never asked about again.",
            "- **Not now:** do nothing. " + ("People keep building the last approved version." if before else "The project stays under \"Coming later\"."), "",
            "## What this is", "",
            f"A project that rebuilds the {quiet(one['console'] or info['console'], 20)} game {game}. "
            + (f"It is {one['percent']}% done. " if isinstance(one["percent"], (int, float)) else "")
            + f"[Open the project]({link}/tree/{info['commit']}).", "",
            "Building it starts scripts the team wrote. They run on the computer of everybody who helps.", "",
            "## What changed", ""]
        if not before:
            lines.append(f"This project is **new** here. It has {len(new)} script files, and nothing of it was approved before.")
        else:
            lines.append(f"{len(changed)} script files are new or different and {len(gone)} are gone, out of {len(new)}. "
                         f"[See the difference]({link}/compare/{before}...{info['commit']}).")
            if one["start"]:
                lines += ["", "**Careful:** nobody has read the version people build now either. It was taken over as it was when checking began."]
            names = [quiet(path, 90) + ("" if path in used else " (the build does not seem to use it)") for path in changed]
            lines += ["", *[f"- {name}" for name in names[:most]]]
            if len(names) > most:
                lines.append(f"- and {len(names) - most} more")
        lines += ["", "## Facts found by fixed rules", "",
                  ("New since the last approved version: " if before else "Found: ") + (", ".join(counts) if counts else "**nothing** of what these rules look for") + ".", "",
                  "No AI had a part in this. The rules find the usual ways; code written to hide something can get past them."]
        def listed(kind: str, found: list[tuple[str, str]]) -> list[str]:
            first = [fact for fact in found if kind in ("binaries", "talks", "unread") or where_used(fact)]
            rest = [fact for fact in found if fact not in first]
            if rest and not first:
                return ["Only in tools the build does not seem to use:", "", *bullets(rest, most)]
            more = ["", "<details><summary>Also in tools the build does not seem to use</summary>", "", *bullets(rest, most), "", "</details>"]
            return bullets(first, most) + (more if rest else [])
        for kind, title in TITLES.items():
            if fresh[kind] or not before:
                lines += ["", f"### {title}", "", *listed(kind, fresh[kind])]
        if before:
            none = [SHORT[kind] for kind in TITLES if not fresh[kind]]
            lines += ["", "Nothing new: " + ", ".join(none) + "."] if none else []
            lines += ["", "<details><summary>What the scripts already did in the version people build now</summary>"]
            for kind, title in TITLES.items():
                same = [fact for fact in now[kind] if fact not in fresh[kind]]
                if same:
                    lines += ["", f"### {title}", "", *bullets(sorted(same, key=lambda fact: not where_used(fact)), most)]
            lines += ["", "</details>"]
        lines += ["", "## Advice from an AI", "",
                  "An AI read the scripts. It can be wrong, and scripts can be written to mislead it. Where it disagrees with the facts, trust the facts.", "",
                  AI_START, AI_WAITING, AI_END, "",
                  f"Commit `{info['commit']}`, scripts `{info['scripts']}`.", "", hidden(one, info, changed, used)]
        return "\n".join(lines) + "\n"
    title = f"{'New build scripts' if before else 'New project with its own build scripts'}: {quiet(one['game'] or info['game'], 60).strip('`')}"
    for most in (40, 20, 10, 4):
        body = text(most)
        if len(body) < 60_000:
            break
    # A name must not skip checks ("[skip ci]") or close an issue ("fixes #1") when the request is merged.
    return re.sub(r"[\[\]#<>]", "", title.replace("@", "(at)")), body


def info_sha(info: dict[str, Any], side: str, path: str) -> str:
    return next((row["sha"] + row["mode"] for row in info.get(side) or [] if row["path"] == path), "")


def hidden(one: dict[str, Any], info: dict[str, Any], changed: list[str], used: set[str]) -> str:
    """For maintainer/scripts.py: which files to give the AI. Changed files first, then what the build uses."""
    rows = {row["path"]: row for row in info["new"] if row["saved"] and not script_facts.BINARY.search(row["path"])}
    order = sorted(rows, key=lambda path: (path not in changed or path not in used, path not in changed, path not in used,
                                           path.startswith("."), path != "configure.py", not path.startswith("tools/"), path))
    files, size = [], 0
    for path in order:
        if path not in changed and path not in used:
            continue
        if len(files) < READ_FILES and size + rows[path]["size"] <= READ_BYTES:
            files.append([path, rows[path]["sha"], path in changed])
            size += rows[path]["size"]
    left = len([path for path in rows if path in changed or path in used]) - len(files)
    data = {"v": 1, "repo": info["repo"], "commit": info["commit"], "scripts": info["scripts"], "before": one["before"], "files": files, "left": left}
    text = json.dumps(data, separators=(",", ":"))
    for character in "<>&":
        text = text.replace(character, f"\\u{ord(character):04x}")
    return f"<!-- decompquest-scripts {text.replace('--', '-' + chr(92) + 'u002d')} -->"


HIDDEN = re.compile(r"^<!-- decompquest-scripts (\{[^\n]*\}) -->$", re.MULTILINE)


def data_of(body: str) -> dict[str, Any]:
    """The hidden data of a request. It is the last such line: everything a stranger wrote stands before it and is inert."""
    found = HIDDEN.findall(body.replace("\r\n", "\n"))
    try:
        data = json.loads(found[-1]) if found else {}
    except ValueError:
        return {}
    fine = isinstance(data, dict) and REPO.fullmatch(str(data.get("repo"))) and COMMIT.fullmatch(str(data.get("commit"))) and HASH.fullmatch(str(data.get("scripts")))
    return data if fine else {}


# ---- GitHub ----

def approval(root: Path, owner: str, data: dict[str, Any], day: str) -> str:
    """reviewed.json with exactly this approval. A project has one; an older one for it is replaced."""
    file = load(root, REVIEWED)
    row = {"repo": data["repo"], "commit": data["commit"], "scripts": data["scripts"], "by": owner, "at": day, "note": "Approved by merging the review request."}
    file["projects"] = sorted([old for old in file["projects"] if old["repo"].lower() != data["repo"].lower()] + [row], key=lambda old: old["repo"].lower())
    return json.dumps(file, indent=2, ensure_ascii=False) + "\n"


def write_branch(hub: Hub, main: str, branch: str, text: str, title: str, *, there: bool) -> str:
    blob = hub.call("POST", "git/blobs", {"content": base64.b64encode(text.encode()).decode(), "encoding": "base64"})["sha"]
    tree = hub.call("POST", "git/trees", {"base_tree": hub.get(f"git/commits/{main}")["tree"]["sha"],
                                          "tree": [{"path": REVIEWED, "mode": "100644", "type": "blob", "sha": blob}]})["sha"]
    commit = hub.call("POST", "git/commits", {"message": title, "tree": tree, "parents": [main]})["sha"]
    if not there:
        try:
            hub.call("POST", "git/refs", {"ref": f"refs/heads/{branch}", "sha": commit})
            return commit
        except HubError as error:
            if error.status != 422:  # left over from an earlier request
                raise
    hub.call("PATCH", f"git/refs/heads/{branch}", {"sha": commit, "force": True})
    return commit


def up_to_date(hub: Hub, pull: dict[str, Any], main: str, text: str) -> bool:
    """The branch sits on today's main and holds our one change, nothing else."""
    if [parent["sha"] for parent in hub.get(f"git/commits/{pull['head']['sha']}")["parents"]] != [main]:
        return False
    files = hub.get(f"pulls/{pull['number']}/files?per_page=5")
    name = hashlib.sha1(b"blob %d\0" % len(text.encode()) + text.encode()).hexdigest()
    return [(file["filename"], file["sha"]) for file in files] == [(REVIEWED, name)]


def refused(hub: Hub, branch: str) -> bool:
    """Somebody closed a request for exactly these scripts. The job itself closes requests too; those do not count."""
    owner = hub.repo.split("/")[0]
    for pull in hub.pages(f"pulls?state=closed&base=main&head={owner}:{branch}"):
        full = hub.get(f"pulls/{pull['number']}")
        if not full.get("merged") and ((hub.get(f"issues/{pull['number']}").get("closed_by") or {}).get("login")) != BOT:
            return True
    return False


def close(hub: Hub, pull: dict[str, Any], why: str) -> None:
    hub.call("POST", f"issues/{pull['number']}/comments", {"body": f"Closed by the listing job, not refused: {why}"})
    hub.call("PATCH", f"pulls/{pull['number']}", {"state": "closed"})
    try:
        hub.call("DELETE", f"git/refs/heads/{pull['head']['ref']}")
    except HubError as error:
        if error.status not in (404, 422):
            raise


def unlock(hub: Hub, heads: dict[int, str], minutes: float, pause: float) -> list[str]:
    """Let GitHub's merge rule see the passed checks. It does not count checks a workflow was started for by hand, so
    without this the owner's merge button stays grey for ever. This reports a result; only the owner merges."""
    said, end = [], time.monotonic() + minutes * 60
    for number, head in heads.items():
        try:
            if hub.counted(head):
                continue
            state = hub.wait_for_checks(head, max(0.0, end - time.monotonic()) / 60, pause)
            if state == "passed":
                hub.count_checks(head, REQUEST_SUCCESS)
            said.append(f"#{number}: checks {state}")
        except HubError as error:
            said.append(f"#{number}: {error}")
    return said


def readme_checks(hub: Hub, minutes: float = 15) -> list[str]:
    """Report CI for the workflow's README proposal. A person still has to merge it."""
    pull = hub.pull_for(README_BRANCH)
    if not pull or pull["state"] != "open":
        return []
    head = pull["head"]
    if (pull["user"]["login"] != BOT or pull["base"]["ref"] != "main" or head["ref"] != README_BRANCH
            or (head.get("repo") or {}).get("full_name") != hub.repo or not COMMIT.fullmatch(head["sha"])
            or not {PERSON, STOP} <= {label["name"] for label in pull["labels"]}):
        raise HubError("Expected the workflow's README pull request with both human review labels")
    hub.start_checks(README_BRANCH, head["sha"])
    return unlock(hub, {pull["number"]: head["sha"]}, minutes, 20)


def refresh(hub: Hub, root: Path, collect: Collector, today: str = "", minutes: float = 15, pause: float = 20) -> list[str]:
    said: list[str] = []
    heads: dict[int, str] = {}
    owner = hub.repo.split("/")[0]
    today = today or dt.datetime.now(dt.timezone.utc).date().isoformat()
    main = subprocess.run(["git", "-C", str(root), "rev-parse", "HEAD"], capture_output=True, text=True, check=True).stdout.strip()
    if hub.main() != main:
        return ["main moved on; the next run continues"]
    want = {branch_of(one["repo"], one["scripts"]): one for one in waiting(root)}
    kept, first = {}, []
    for pull in hub.pages("pulls?state=open&base=main"):
        branch = pull["head"]["ref"]
        if not branch.startswith(PREFIX) or pull["user"]["login"] != BOT or (pull["head"].get("repo") or {}).get("full_name") != hub.repo:
            continue
        if branch in want:
            kept[branch] = pull
            continue
        newer = next((one for one in want.values() if branch_of(one["repo"], "")[:-1] == branch[:-17]), None)
        close(hub, pull, "the team changed its scripts again, so a newer request takes its place." if newer
              else "these scripts no longer wait for an answer.")
        said.append(f"closed #{pull['number']}")
        if newer:
            first.append(branch_of(newer["repo"], newer["scripts"]))  # keeps its place in the queue
    for branch, pull in kept.items():
        try:
            data = data_of(hub.get(f"pulls/{pull['number']}")["body"])
            if not data or data["scripts"] != want[branch]["scripts"]:
                said.append(f"#{pull['number']} has lost its data; close it to refuse")
                continue
            day = data.get("day") or str(pull.get("created_at", today))[:10]
            text = approval(root, owner, data, day)
            head = pull["head"]["sha"]
            if not up_to_date(hub, pull, main, text):
                head = write_branch(hub, main, branch, text, pull["title"], there=True)
                said.append(f"moved #{pull['number']} to the newest main")
            hub.start_checks(branch, head)
            heads[pull["number"]] = head
        except HubError as error:
            said.append(f"#{pull['number']}: {error}")
    order = first + [branch for branch in want if branch not in first]
    count = len(kept)
    for branch in order:
        if branch in kept:
            continue
        if count >= MOST_OPEN:
            said.append("more projects wait; five requests are open")
            break
        one = want[branch]
        try:
            if refused(hub, branch):
                said.append(f"{one['repo']}: these scripts were refused")
                continue
            with tempfile.TemporaryDirectory() as temporary:
                info = collect(one, Path(temporary))
                if not info.get("ready"):
                    said.append(f"{one['repo']}: {info.get('why')}")
                    continue
                title, body = describe(one, info, Path(temporary))
            text = approval(root, owner, info, today)
            head = write_branch(hub, main, branch, text, title, there=False)
            pull = hub.call("POST", "pulls", {"title": title, "head": branch, "base": "main", "body": body})
            count += 1
            said.append(f"opened #{pull['number']} for {one['repo']}")
            hub.add_labels(pull["number"], PERSON, STOP)
            hub.call("POST", f"issues/{pull['number']}/assignees", {"assignees": [owner]})
            hub.start_checks(branch, head)
            heads[pull["number"]] = head
        except Exception as error:  # one strange project must not keep the others waiting
            said.append(f"{one['repo']}: {type(error).__name__}: {str(error)[:300]}")
    return said + unlock(hub, heads, minutes, pause)


def check_approvals(hub: Hub) -> list[str]:
    """Every recent change of reviewed.json must have been merged by the owner in person. GitHub says who merged."""
    owner, problems = hub.repo.split("/")[0].lower(), []
    for commit in hub.get(f"commits?sha=main&path={REVIEWED}&per_page=30"):
        by = set()
        for pull in hub.get(f"commits/{commit['sha']}/pulls"):
            full = hub.get(f"pulls/{pull['number']}")
            if full.get("merged") and full.get("merge_commit_sha") == commit["sha"]:
                by.add(str((full.get("merged_by") or {}).get("login", "")).lower())
        if by != {owner}:
            problems.append(f"{commit['sha'][:10]} changed the approvals, but the owner did not merge it")
    return problems


def scanner(root: Path) -> Collector:
    def collect(one: dict[str, Any], folder: Path) -> dict[str, Any]:
        subprocess.run(["go", "run", "./scanner", "-scripts", one["repo"], "-version", one["version"], "-expect", one["scripts"],
                        "-before", one["before"], "-out", str(folder)], cwd=root, check=True, timeout=600)
        return load(folder, "info.json")
    return collect


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("do", choices=["check-approvals", "refresh", "readme-checks"])
    parser.add_argument("--repo", required=True)
    args = parser.parse_args()
    hub, root = Hub(args.repo, os.environ["GITHUB_TOKEN"]), Path(__file__).resolve().parents[2]
    try:
        if args.do == "readme-checks":
            said = readme_checks(hub)
        elif args.do == "check-approvals":
            said = check_approvals(hub)
        else:
            said = refresh(hub, root, scanner(root))
    except HubError as error:
        print(f"stopped: {error}")
        return 1
    print("\n".join(said) or "nothing to do")
    return 1 if said and args.do == "check-approvals" else 0


if __name__ == "__main__":
    sys.exit(main())
