#!/usr/bin/env python3
"""May a pull request of the hourly submissions job merge by itself? Fixed rules, no judgement and no network.

  registry_merge.py --base OLD_CHECKOUT --head NEW_CHECKOUT [--again SECOND_RUN]

SECOND_RUN is a checkout of the base in which a separate, fresh run of the job was made. Safe means one of:

  * the change only stops things: a pause, a lower limit, a withdrawn agreement, a project taken out; or
  * a second run of the job wrote the same five files.

In both cases only the job's own files may change, and only submitted projects. For every other project just the
checked commit may move, and only while its build scripts are the same, are the public template, or were reviewed. Prints JSON and exits 0 when safe,
1 when a person is needed. Nothing merges because of this script alone: a workflow has to be told to use it.
"""

from __future__ import annotations

import argparse
import json
import re
import subprocess
import sys
from pathlib import Path

FILES = ("registry/submissions.json", "registry/projects.json", "app/projects.json", "registry/launch.json", "registry/pins.json")
REVIEWED = "internal/projcheck/reviewed.json"  # written by the owner only, never by the job
START = "starting point, not read by a person"  # projcheck.ByStart; only a person adds those
MOVING = ("progressPct", "lastActivity")  # numbers that change between two runs and steer nothing
MAX_CHANGED = 25
MAX_NEW = 5
COMMIT = re.compile(r"[0-9a-f]{40}")
REPO = re.compile(r"[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}")
ID = re.compile(r"[a-z0-9][a-z0-9_-]{0,40}")


def load(root: Path, name: str) -> object:
    def once(pairs: list[tuple[str, object]]) -> dict[str, object]:
        found = dict(pairs)
        if len(found) != len(pairs):
            raise ValueError(f"{name}: a key appears twice")
        return found
    return json.loads((root / name).read_text(encoding="utf-8"), object_pairs_hook=once)


def by_repo(rows: list[dict], what: str) -> dict[str, dict]:
    out: dict[str, dict] = {}
    for row in rows:
        key = str(row["repo"]).lower()
        if key in out:
            raise ValueError(f"{what}: {key} appears twice")
        out[key] = row
    if len({row.get("id") for row in rows}) != len(rows) and what in ("projects", "launch"):
        raise ValueError(f"{what}: an id appears twice")
    return out


def stops_only(old: dict | None, new: dict | None, old_rules: dict | None, new_rules: dict | None) -> bool:
    """Nobody can do anything after this change that they could not do before it."""
    if new is not None:
        if old is None:
            return False
        steady = {key: value for key, value in new.items() if key not in (*MOVING, "supported", "supportNote", "review", "finished")}
        before = {key: value for key, value in old.items() if key not in (*MOVING, "supported", "supportNote", "review", "finished")}
        steady.setdefault("pin", before.get("pin"))
        before.setdefault("pin", None)
        if steady != before or (new["supported"] and not old["supported"]):
            return False
        if new["supported"] and new.get("finished") != old.get("finished"):
            return False
    if new_rules == old_rules or new_rules is None:
        return True
    if new_rules["consent"] == "none":
        return True
    if old_rules is None or old_rules["consent"] != "agreed":
        return False
    limits = ("paused", "pauseReason", "maxOpen", "batch")
    if {k: v for k, v in new_rules.items() if k not in limits} != {k: v for k, v in old_rules.items() if k not in limits}:
        return False
    return (new_rules["maxOpen"] <= old_rules["maxOpen"] and new_rules["batch"] <= old_rules["batch"]
            and (new_rules["paused"] or not old_rules["paused"]))


def check(base: Path, head: Path, again: Path | None, changed: list[str]) -> dict[str, object]:
    problems: list[str] = []
    other = sorted(set(changed) - set(FILES))
    if other:
        problems.append("other files changed: " + ", ".join(ascii(name) for name in other[:5]))
        return {"safe": False, "stops_only": False, "problems": problems}
    if (head / FILES[1]).read_bytes() != (head / FILES[2]).read_bytes():
        problems.append("the two project lists differ")
    old_all, new_all = load(base, FILES[1]), load(head, FILES[1])
    old, new = by_repo(old_all, "projects"), by_repo(new_all, "projects")
    old_rules = by_repo(load(base, FILES[3])["projects"], "launch")
    new_file = load(head, FILES[3])
    new_rules = by_repo(new_file["projects"], "launch")
    old_subs = by_repo(load(base, FILES[0])["projects"], "submissions")
    subs_file = load(head, FILES[0])
    subs = by_repo(subs_file["projects"], "submissions")
    reviews = by_repo(load(base, REVIEWED)["projects"], "reviewed")
    if new_file.get("schema") != 1 or subs_file.get("schema") != 1:
        problems.append("unknown file version")

    pins_file = load(head, FILES[4])
    old_pins, pins = by_repo(load(base, FILES[4])["projects"], "pins"), by_repo(pins_file["projects"], "pins")
    if pins_file.get("schema") != 1:
        problems.append("unknown file version")
    problems += check_pins(old_pins, pins, reviews)

    submitted = set(subs) | {str(s["was"]).lower() for s in subs.values() if s.get("was")}
    if set(old_subs) - submitted:
        problems.append("a submission disappeared without a trace")
    touched, stopping = set(), True
    for repo in sorted(set(old) | set(new) | set(old_rules) | set(new_rules)):
        if old.get(repo) == new.get(repo) and old_rules.get(repo) == new_rules.get(repo):
            continue
        if repo not in submitted and only_pin(old.get(repo), new.get(repo)) and old_rules.get(repo) == new_rules.get(repo):
            stopping = False
            if new[repo].get("pin") != pins.get(repo, {}).get("commit"):
                problems.append(f"{ascii(repo)}: people would build code that nobody checked")
            continue
        touched.add(repo)
        if repo not in submitted:
            problems.append(f"{ascii(repo)} was not submitted but changed")
        if not stops_only(old.get(repo), new.get(repo), old_rules.get(repo), new_rules.get(repo)):
            stopping = False
    if [p["id"] for p in old_all if p["repo"].lower() in new and p["repo"].lower() not in submitted] != [
            p["id"] for p in new_all if p["repo"].lower() in old and p["repo"].lower() not in submitted]:
        problems.append("the order of other projects changed")
    if len(touched) > MAX_CHANGED:
        problems.append(f"{len(touched)} projects changed at once")
    if len([repo for repo in new if repo not in old]) > MAX_NEW:
        problems.append("too many new projects at once")

    for repo in sorted(touched):
        entry, rules, sub = new.get(repo), new_rules.get(repo), subs.get(repo)
        say = lambda text: problems.append(f"{ascii(repo)}: {text}")
        if sub is None:  # an old name after a rename
            if entry or rules:
                say("changed under an old name")
            continue
        if not REPO.fullmatch(sub["repo"]) or (entry and (not ID.fullmatch(entry["id"]) or entry["repo"] != sub["repo"])):
            say("unsafe name")
        if repo in old and entry and entry["id"] != old[repo]["id"]:
            say("its id changed")
        approval = sub.get("approval")
        if entry and entry["supported"] and ((rules or {}).get("consent") == "agreed" or steady(entry) != steady(old.get(repo))):
            before = (old_subs.get(repo) or {}).get("approval") or {}
            how = (approval or {}).get("how")
            fine = {"template": True, "review": approval and (reviews.get(repo, {}).get("scripts") == approval["scripts"] or before == approval),
                    START: approval and approval["scripts"] in (before.get("scripts"), old_pins.get(repo, {}).get("scripts"))}.get(how, False)
            if not fine or not COMMIT.fullmatch(str(entry.get("pin"))) or entry["pin"] != approval["commit"]:
                say("people would build code that nobody checked")
            if entry["template"] != "dtk" or entry["console"] not in ("GameCube", "Wii") or entry.get("gate"):
                say("people would build something the app does not know")
        if rules and rules["consent"] == "agreed":
            url = re.fullmatch(r"https://github\.com/" + re.escape(sub["repo"]) + r"/blob/([A-Za-z0-9_./-]{1,100})/decompquest\.json",
                               rules.get("consentUrl", ""))
            if not sub["agreed"] or not url or ".." in url[1] or not entry or rules["id"] != entry["id"]:
                say("an agreement without the team's own file")
            if not (0 <= rules["maxOpen"] <= 10 and 1 <= rules["batch"] <= 50):
                say("limits out of range")

    if not problems and not stopping:
        if again is None:
            problems.append("it lets people do something new, and no second run confirmed it")
        else:
            for name in FILES:
                if steady(load(again, name)) != steady(load(head, name)):
                    problems.append(f"a second run wrote something else in {name}")
    return {"safe": not problems, "stops_only": stopping, "problems": problems}


def only_pin(old: dict | None, new: dict | None) -> bool:
    return bool(old and new and new.get("pin")) and {**old, "pin": None} == {**new, "pin": None}


def check_pins(old: dict[str, dict], new: dict[str, dict], reviews: dict[str, dict]) -> list[str]:
    problems = [f"{ascii(repo)}: its checked commit disappeared" for repo in sorted(set(old) - set(new))]
    for repo, row in new.items():
        before = old.get(repo, {})
        if row == before:
            continue
        same = row["scripts"] == before.get("scripts")
        fine = row["how"] == "template" or row["how"] == "review" and row["scripts"] in (
            reviews.get(repo, {}).get("scripts"), before.get("scripts") if before.get("how") == "review" else None)
        if not (fine or same and row["how"] == before["how"]) or row["how"] not in ("template", "review", START):
            problems.append(f"{ascii(repo)}: people would build code that nobody checked")
        if before and row["repoId"] != before["repoId"]:
            problems.append(f"{ascii(repo)}: another repository")
        approved = reviews.get(repo, {})
        chosen = row["how"] == "review" and row["commit"] == approved.get("commit") and row["scripts"] == approved.get("scripts")
        if row.get("held") and not chosen and (row["commit"], row["scripts"], row["how"]) != (before.get("commit"), before.get("scripts"), before.get("how")):
            problems.append(f"{ascii(repo)}: a held project moved")
        if row.get("config") and row.get("config") != before.get("config"):
            problems.append(f"{ascii(repo)}: its settings files need a look")
        if not REPO.fullmatch(row["repo"]) or not COMMIT.fullmatch(row["commit"]):
            problems.append(f"{ascii(repo)}: unsafe name or commit")
    return problems


def steady(value: object) -> object:
    if isinstance(value, dict):
        return {key: steady(item) for key, item in value.items() if key not in MOVING}
    return [steady(item) for item in value] if isinstance(value, list) else value


def changed_files(base: Path, head: Path) -> list[str]:
    """Every path that differs, from the two checkouts themselves."""
    done = subprocess.run(["git", "diff", "--no-index", "--name-only", "-z", "--no-renames", str(base), str(head)],
                          capture_output=True, check=False)
    if done.returncode not in (0, 1):
        raise ValueError("the two checkouts could not be compared")
    names = set()
    for name in done.stdout.decode("utf-8", "surrogateescape").split("\0"):
        for root in (str(base), str(head)):
            for prefix in (root, root.lstrip("/")):
                if name.startswith(prefix + "/"):
                    name = name[len(prefix) + 1:]
        if name and name != ".git" and not name.startswith(".git/"):
            names.add(name)
    return sorted(names)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--base", type=Path, required=True)
    parser.add_argument("--head", type=Path, required=True)
    parser.add_argument("--again", type=Path)
    args = parser.parse_args()
    try:
        base, head = args.base.resolve(), args.head.resolve()
        result = check(base, head, args.again, changed_files(base, head))
    except (OSError, ValueError, KeyError, TypeError, AttributeError) as error:
        result = {"safe": False, "stops_only": False, "problems": [f"the files could not be read: {type(error).__name__}"]}
    print(json.dumps(result, indent=1))
    return 0 if result["safe"] else 1


if __name__ == "__main__":
    sys.exit(main())
