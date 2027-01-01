#!/usr/bin/env python3
"""python3 tools/ci/registry_merge_test.py"""

from __future__ import annotations

import copy
import json
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import build_site  # noqa: E402
import registry_merge as merge  # noqa: E402

PIN, NEXT, SCRIPTS = "a" * 40, "b" * 40, "c" * 64
APPROVAL = {"commit": PIN, "scripts": SCRIPTS, "how": "template"}
PROJECT = {"id": "quest", "repo": "team/quest", "game": "Quest", "console": "GameCube", "template": "dtk", "supported": True, "gate": "",
           "finished": False, "progressPct": 1, "lastActivity": "x", "pin": PIN}
RULES = {"id": "quest", "repo": "team/quest", "consent": "agreed", "consentUrl": "https://github.com/team/quest/blob/main/decompquest.json",
         "maxOpen": 3, "batch": 3, "paused": False}
SUB = {"repo": "team/quest", "repoId": 7, "state": "listed", "agreed": True, "approval": APPROVAL, "project": PROJECT}
OTHER = {**PROJECT, "id": "other", "repo": "some/other"}
OTHER_RULES = {"id": "other", "repo": "some/other", "consent": "none", "maxOpen": 3, "batch": 3, "paused": False}
OTHER_PIN = {"repo": "some/other", "repoId": 8, "commit": PIN, "scripts": SCRIPTS, "how": merge.START}


def state(listed: bool = True) -> dict:
    return copy.deepcopy({"projects": [OTHER] + [PROJECT] * listed, "pins": [OTHER_PIN, {**OTHER_PIN, "repo": "third/one", "repoId": 9}], "rules": [OTHER_RULES] + [RULES] * listed, "subs": [SUB] * listed, "reviews": [{"repo": "third/one", "scripts": "e" * 64}, {"repo": "fourth/one", "scripts": "e" * 64}]})


class Test(unittest.TestCase):
    def setUp(self) -> None:
        self.root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root)

    def write(self, name: str, data: dict) -> Path:
        root = self.root / name
        for path, value in {"registry/projects.json": data["projects"], "app/projects.json": data.get("copy", data["projects"]),
                            "registry/pins.json": {"schema": 1, "projects": data["pins"]},
                            "registry/launch.json": {"schema": 1, "projects": data["rules"]},
                            "registry/submissions.json": {"schema": 1, "projects": data["subs"]},
                            "internal/projcheck/reviewed.json": {"schema": 1, "projects": data["reviews"]}, **data.get("extra", {})}.items():
            (root / path).parent.mkdir(parents=True, exist_ok=True)
            (root / path).write_text(json.dumps(value))
        return root

    def judge(self, base: dict, head: dict, again: dict | None = None) -> dict:
        a, b = self.write("base", base), self.write("head", head)
        return merge.check(a, b, self.write("again", again) if again else None, merge.changed_files(a, b))

    def edit(self, change) -> dict:
        data = state()
        change(data)
        return data

    def test_new_project_needs_a_second_run(self) -> None:
        self.assertFalse(self.judge(state(False), state())["safe"])
        self.assertTrue(self.judge(state(False), state(), state())["safe"])
        moved = self.edit(lambda d: d["projects"][1].update(progressPct=50, lastActivity="later"))
        self.assertTrue(self.judge(state(False), state(), moved)["safe"], "progress may differ between two runs")
        self.assertFalse(self.judge(state(False), state(), self.edit(lambda d: d["projects"][1].update(pin=NEXT)))["safe"])

    def test_team_publication_follows_registry_only_merges(self) -> None:
        previous = self.write("empty", state(False))
        readmes = ("README.md", "docs/launch/README.launch.md")
        for name in readmes:
            (previous / name).parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(build_site.ROOT / name, previous / name)
        build_site.update_readmes(previous)
        paused = self.edit(lambda d: d["rules"][1].update(paused=True))
        withdrawn = state()
        withdrawn["rules"][1] = {**OTHER_RULES, "id": "quest", "repo": "team/quest"}
        withdrawn["subs"][0]["agreed"] = False
        for step, data, promote in (("first", state(), True), ("pause", paused, False),
                                    ("resume", state(), True), ("withdraw", withdrawn, False)):
            head = self.write(step, data)
            for name in readmes:
                (head / name).parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(previous / name, head / name)
            again = self.write(step + "-again", data) if promote else None
            changed = merge.changed_files(previous, head)
            result = merge.check(previous, head, again, changed)
            self.assertTrue(result["safe"], result)
            self.assertEqual(result["stops_only"], not promote)
            self.assertEqual(RULES["consentUrl"] in build_site.teams_page(build_site.partners(head)), promote)
            build_site.update_readmes(head)
            for name in readmes:
                self.assertEqual(RULES["consentUrl"] in (head / name).read_text(encoding="utf-8"), promote)
            self.assertFalse(merge.check(previous, head, again, merge.changed_files(previous, head))["safe"])
            previous = head

    def test_a_checked_commit_moves_only_with_the_same_scripts(self) -> None:
        def move(d, **pin):
            d["projects"][0]["pin"] = NEXT
            d["pins"][0].update(commit=NEXT, **pin)
        plain = self.edit(move)
        self.assertFalse(self.judge(state(), plain)["safe"], "needs the second run")
        result = self.judge(state(), plain, plain)
        self.assertTrue(result["safe"] and not result["stops_only"], result)
        held = self.edit(lambda d: d["pins"][0].update(held="The build scripts changed.", waiting="d" * 64))
        self.assertTrue(self.judge(state(), held)["safe"])
        reviewed = state()
        reviewed["reviews"] += [{"repo": "some/other", "scripts": "d" * 64}]
        after = copy.deepcopy(reviewed)
        move(after, scripts="d" * 64, how="review")
        self.assertTrue(self.judge(reviewed, after, after)["safe"])

        # The team changed its scripts again since, so the pin goes to the commit that was read.
        reviewed["reviews"][-1]["commit"] = NEXT
        after["reviews"] = reviewed["reviews"]
        after["pins"][0].update(held="The build scripts changed.", waiting="f" * 64)
        self.assertTrue(self.judge(reviewed, after, after)["safe"])
        reviewed["reviews"][-1]["commit"] = PIN
        after["reviews"] = reviewed["reviews"]
        self.assertFalse(self.judge(reviewed, after, after)["safe"])

        def first(d):
            del d["pins"][0]
            d["projects"][0].pop("pin")
        for name, base, change in (
                ("other scripts", state(), lambda d: move(d, scripts="d" * 64)),
                ("made-up review", state(), lambda d: move(d, scripts="d" * 64, how="review")),
                ("start called review", state(), lambda d: move(d, how="review")),
                ("made-up reason", state(), lambda d: move(d, how="fine")),
                ("new starting point", self.edit(first), lambda d: None),
                ("only the list", state(), lambda d: d["projects"][0].update(pin=NEXT)),
                ("another repository", state(), lambda d: move(d, repoId=9)),
                ("held but moved", state(), lambda d: move(d, held="x")),
                ("no pin left", state(), lambda d: d["projects"][0].pop("pin")),
                ("row gone", state(), lambda d: d["pins"].clear()),
                ("more than the pin", state(), lambda d: (move(d), d["projects"][0].update(sha1="x")))):
            with self.subTest(name):
                head = self.edit(change)
                self.assertFalse(self.judge(base, head, head)["safe"])

    def test_stops_need_no_second_run(self) -> None:
        def gone(d):
            del d["projects"][1]
            d["rules"][1] = {**OTHER_RULES, "id": "quest", "repo": "team/quest"}
            d["subs"][0] = {"repo": "team/quest", "state": "waiting", "agreed": False}
        for name, change in {"pause": lambda d: d["rules"][1].update(paused=True, pauseReason="Holiday"),
                             "fewer": lambda d: d["rules"][1].update(maxOpen=1, batch=1), "gone": gone,
                             "not workable": lambda d: d["projects"][1].update(supported=False, review="x")}.items():
            with self.subTest(name):
                result = self.judge(state(), self.edit(change))
                self.assertTrue(result["safe"] and result["stops_only"], result)

    def test_starts_are_not_stops(self) -> None:
        for name, change in {"more": lambda d: d["rules"][1].update(maxOpen=4), "batch": lambda d: d["rules"][1].update(batch=9),
                             "prefix": lambda d: d["rules"][1].update(branchPrefix="x/"), "pin": lambda d: (
                                 d["projects"][1].update(pin=NEXT), d["subs"][0]["approval"].update(commit=NEXT)),
                             "branch": lambda d: d["projects"][1].update(branch="x")}.items():
            with self.subTest(name):
                self.assertFalse(self.judge(state(), self.edit(change))["safe"])
        paused = self.edit(lambda d: d["rules"][1].update(paused=True))
        self.assertFalse(self.judge(paused, state())["safe"])

    def test_never(self) -> None:
        """Not even when a second run agrees."""
        for name, change in {
            "another project": lambda d: d["projects"][0].update(game="x"),
            "another project's rules": lambda d: d["rules"][0].update(consent="agreed"),
            "another project's removal": lambda d: d["projects"].pop(0),
            "unchecked commit": lambda d: d["projects"][1].update(pin=NEXT),
            "no commit": lambda d: (d["projects"][1].pop("pin"), d["projects"][1].update(game="x")),
            "no approval": lambda d: (d["subs"][0].pop("approval"), d["projects"][1].update(game="x")),
            "review nobody made": lambda d: (d["subs"][0]["approval"].update(how="review"), d["projects"][1].update(game="x")),
            "unknown approval": lambda d: (d["subs"][0]["approval"].update(how="trust me"), d["projects"][1].update(game="x")),
            "agreement elsewhere": lambda d: d["rules"][1].update(consentUrl="https://github.com/evil/x/blob/main/decompquest.json"),
            "agreement in an issue": lambda d: d["rules"][1].update(consentUrl="https://github.com/team/quest/issues/1"),
            "agreement in a folder above": lambda d: d["rules"][1].update(consentUrl="https://github.com/team/quest/blob/../../x/decompquest.json"),
            "no agreement": lambda d: (d["subs"][0].update(agreed=False), d["rules"][1].update(maxOpen=4)),
            "limits": lambda d: d["rules"][1].update(maxOpen=99),
            "new id": lambda d: (d["projects"][1].update(id="q"), d["rules"][1].update(id="q")),
            "other console": lambda d: d["projects"][1].update(console="PC"),
            "a command": lambda d: d["projects"][1].update(gate="python3 x.py"),
            "copies differ": lambda d: d.update(copy=[OTHER]),
            "approvals": lambda d: d.update(reviews=[{"repo": "team/quest", "scripts": SCRIPTS}]),
            "a workflow": lambda d: d.update(extra={".github/workflows/x.yml": {}}),
            "app code": lambda d: d.update(extra={"app/main.go": {}}),
            "forgotten submission": lambda d: d.update(subs=[]),
            "twice": lambda d: d["projects"].append(d["projects"][1]),
        }.items():
            with self.subTest(name):
                head = self.edit(change)
                try:
                    self.assertFalse(self.judge(state(), head, copy.deepcopy(head))["safe"])
                except ValueError:
                    pass

    def test_flood(self) -> None:
        def many(d):
            for n in range(6):
                d["projects"].append({**PROJECT, "id": f"q{n}", "repo": f"team/q{n}"})
                d["rules"].append({**RULES, "id": f"q{n}", "repo": f"team/q{n}", "consentUrl": f"https://github.com/team/q{n}/blob/main/decompquest.json"})
                d["subs"].append({**SUB, "repo": f"team/q{n}"})
        head = self.edit(many)
        self.assertIn("too many new projects at once", self.judge(state(), head, copy.deepcopy(head))["problems"])

    def test_no_change(self) -> None:
        self.assertTrue(self.judge(state(), state())["safe"])


if __name__ == "__main__":
    unittest.main()
