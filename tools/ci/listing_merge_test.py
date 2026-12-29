#!/usr/bin/env python3
"""python3 tools/ci/listing_merge_test.py  (real git, stand-in GitHub)"""

from __future__ import annotations

import json
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import fake_hub  # noqa: E402
import listing_merge as job  # noqa: E402
import registry_merge_test as sample  # noqa: E402
from hub import Hub  # noqa: E402


def paused(data: dict) -> None:
    data["rules"][1].update(paused=True, pauseReason="Holiday")


class WorkflowTest(unittest.TestCase):
    def test_only_main_can_run_the_privileged_listing_job(self) -> None:
        workflow = (Path(__file__).resolve().parents[2] / ".github/workflows/submissions.yml").read_text()
        listing, steps = workflow.split("\n  listing:\n", 1)[1].split("\n    steps:", 1)
        self.assertIn("    if: github.ref == 'refs/heads/main'", listing.splitlines())
        self.assertIn('      - run: test "$GITHUB_REF" = refs/heads/main', steps.split("      - uses:", 1)[0].splitlines())
        ask = workflow.split("\n  ask:\n", 1)[1].split("\n    steps:", 1)[0]
        self.assertIn("    if: ${{ !cancelled() && github.ref == 'refs/heads/main' }}", ask.splitlines())
        self.assertEqual(workflow.count("statuses: write"), 2)
        for job in (listing, ask):
            self.assertTrue(any(line.startswith("      statuses: write") for line in job.splitlines()))


class Test(unittest.TestCase):
    def setUp(self) -> None:
        self.root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root)
        self.hub = fake_hub.FakeHub()
        self.addCleanup(self.hub.close)
        self.origin, self.main = self.root / "origin", self.root / "main"
        self.origin.mkdir()
        self.git("init", "-q", "-b", "main")
        self.git("config", "uploadpack.allowAnySHA1InWant", "true")
        self.write(self.origin, sample.state())
        (self.origin / "README.md").write_text("x")
        self.hub.main = self.commit()
        subprocess.run(["git", "clone", "-q", str(self.origin), str(self.main)], check=True)

    def git(self, *arguments: str) -> str:
        return subprocess.run(["git", "-C", str(self.origin), "-c", "user.name=t", "-c", "user.email=t", *arguments],
                              check=True, capture_output=True, text=True).stdout.strip()

    def commit(self) -> str:
        self.git("add", "-A")
        self.git("commit", "-qm", "x")
        return self.git("rev-parse", "HEAD")

    def write(self, root: Path, data: dict) -> None:
        for path, value in {"registry/projects.json": data["projects"], "app/projects.json": data["projects"],
                            "registry/pins.json": {"schema": 1, "projects": data["pins"]},
                            "registry/launch.json": {"schema": 1, "projects": data["rules"]},
                            "registry/submissions.json": {"schema": 1, "projects": data["subs"]},
                            "internal/projcheck/reviewed.json": {"schema": 1, "projects": data["reviews"]}}.items():
            (root / path).parent.mkdir(parents=True, exist_ok=True)
            (root / path).write_text(json.dumps(value))

    def propose(self, change, also=lambda folder: None, again=None) -> dict:
        """A pull request with this change, and the second run's files."""
        data = sample.state()
        change(data)
        self.git("checkout", "-qb", job.BRANCH)
        self.write(self.origin, data)
        also(self.origin)
        head = self.commit()
        second = sample.state()
        (again or change)(second)
        self.write(self.root / "again", second)
        return self.hub.open(job.BRANCH, head)

    def run_job(self, switch: str = "on", minutes: float = 0) -> str:
        return job.run(Hub(fake_hub.REPO, "t", self.hub.url), self.main, self.root / "again", switch, minutes, 0)

    def refused(self, pull: dict, why: str, result: str = "refused") -> None:
        self.assertEqual(self.run_job(), result)
        self.assertFalse(pull["merged"])
        self.assertEqual(pull["state"], "open")
        self.assertNotIn("PUT pulls/1/merge", self.hub.writes)
        self.assertRegex(self.hub.said(1), why)
        self.assertNotIn('"event":"listed"', self.hub.said(1))
        self.assertEqual(job.PERSON in self.hub.names(1), result == "refused")

    def test_a_stop_is_merged_and_recorded(self) -> None:
        pull = self.propose(paused, again=lambda data: None)
        self.assertEqual(self.run_job(), "merged")
        self.assertTrue(pull["merged"])
        self.assertEqual(self.hub.started, [job.BRANCH], "GitHub does not start the checks by itself")
        lines = self.hub.said(1).splitlines()
        self.assertEqual(lines[0], f"Merged by the listing job at commit `{pull['head']['sha']}`.")
        found = re.fullmatch(r"<!-- decompquest-record (\{.*\}) -->", lines[1])
        data = json.loads(found[1])
        self.assertEqual((data["v"], data["event"], data["pull"], data["head"], data["base"]), (1, "listed", 1, pull["head"]["sha"], self.hub.main))
        self.assertIn("stops", data["rules"])
        self.assertIn(job.RULES["checked-code"], self.hub.said(1))

    def test_something_new_needs_the_second_run(self) -> None:
        def more(data):
            data["rules"][1].update(maxOpen=4)
        self.refused(self.propose(more, again=lambda data: None), "second run wrote something else")

    def test_something_new_is_merged_when_both_runs_agree(self) -> None:
        self.propose(lambda data: data["rules"][1].update(maxOpen=4))
        self.assertEqual(self.run_job(), "merged")
        self.assertIn('"same"', self.hub.said(1))

    def test_a_missing_second_run_is_refused(self) -> None:
        pull = self.propose(paused)
        (self.root / "again/registry/pins.json").unlink()
        self.refused(pull, "second run left no registry/pins.json")

    def test_other_files_are_never_merged(self) -> None:
        for number, name in enumerate(("README.md", "tools/ci/registry_merge.py", "internal/projcheck/reviewed.json", ".github/workflows/ci.yml")):
            with self.subTest(name):
                if number:
                    self.doCleanups()
                    self.setUp()

                def also(folder: Path, name=name) -> None:
                    (folder / name).parent.mkdir(parents=True, exist_ok=True)
                    (folder / name).write_text('{"schema":1,"projects":[]} ')
                self.refused(self.propose(paused, also), "it also changes")

    def test_the_judge_in_the_pull_request_is_ignored(self) -> None:
        self.refused(self.propose(lambda data: data["projects"][0].update(sha1="x"), lambda folder: (
            (folder / "tools/ci").mkdir(parents=True), (folder / "tools/ci/registry_merge.py").write_text("def check(*a): return {'safe': True}"))), "it also changes")

    def test_a_link_instead_of_a_file(self) -> None:
        def link(folder: Path) -> None:
            (folder / "registry/pins.json").unlink()
            (folder / "registry/pins.json").symlink_to("/etc/hostname")
        self.refused(self.propose(paused, link), "no longer an ordinary file")

    def test_unreadable_files(self) -> None:
        self.refused(self.propose(paused, lambda folder: (folder / "registry/launch.json").write_text("{")), "could not be read")

    def test_unsafe_content(self) -> None:
        self.refused(self.propose(lambda data: data["projects"][0].update(sha1="x")), "was not submitted but changed")

    def test_the_switch(self) -> None:
        pull = self.propose(paused)
        for value in ("", "off", "ON", "true"):
            self.assertEqual(self.run_job(value), "off")
        self.assertFalse(pull["merged"])
        self.assertIn("switched off", self.hub.said(1))
        self.assertEqual(len(self.hub.comments), 1, "one comment, kept up to date")
        self.assertEqual(self.hub.started, [job.BRANCH], "a person still gets the checks, once")

    def test_labels_and_wrong_pull_requests(self) -> None:
        pull = self.propose(paused)
        for change, why in (({"labels": [{"name": "no-auto-merge"}]}, "no-auto-merge"), ({"user": {"login": "someone"}}, "not opened by the listing job"),
                            ({"draft": True}, "draft"), ({"base": {"ref": "other"}}, "does not go to main"),
                            ({"head": {**pull["head"], "repo": {"full_name": "someone/quest"}}}, "not opened by the listing job")):
            with self.subTest(why):
                before = {key: pull[key] for key in change}
                pull.update(change)
                self.refused(pull, why)
                pull.update(before, labels=[])

    def test_checks(self) -> None:
        pull = self.propose(paused)
        self.hub.auto_check = "failure"
        self.refused(pull, "is failed")
        self.hub.checks[pull["head"]["sha"]] = "running"
        pull["labels"] = []
        self.refused(pull, "is running", "waiting")
        self.hub.checks[pull["head"]["sha"]], self.hub.check_app = "success", "someone-else"
        self.refused(pull, "is missing", "waiting")
        self.assertEqual(self.hub.counted, set(), "a check that did not pass must never be reported as passed")
        self.assertFalse(self.hub.statuses)

    def test_the_merge_rule_sees_the_check(self) -> None:
        pull = self.propose(paused)
        self.assertEqual(self.run_job(), "merged")
        self.assertEqual(self.hub.counted, {pull["head"]["sha"]})
        self.assertLess(self.hub.writes.index(f"POST statuses/{pull['head']['sha']}"), self.hub.writes.index("PUT pulls/1/merge"))

    def test_status_submission_fails(self) -> None:
        pull = self.propose(paused)
        self.hub.fail = {"POST statuses/"}
        self.refused(pull, "500 to POST statuses/")
        self.assertNotIn("Merged by the listing job", self.hub.said(1))
        self.assertFalse(self.hub.counted)

    def test_newer_check_starts_while_recording(self) -> None:
        pull = self.propose(paused)
        head = pull["head"]["sha"]
        answer = self.hub.answer

        def rerun(method, path, query, body):
            status, data = answer(method, path, query, body)
            if path == f"commits/{head}/check-runs" and job.RECORD in self.hub.said(1):
                runs = data["check_runs"]
                runs.append(dict(runs[0], id=2, status="in_progress", conclusion=None))
            return status, data

        self.hub.answer = rerun
        self.refused(pull, "is running", "waiting")
        self.assertNotIn(f"POST statuses/{head}", self.hub.writes)
        self.assertNotIn("Merged by the listing job", self.hub.said(1))

    def test_newer_workflow_has_no_required_job_yet(self) -> None:
        pull = self.propose(paused)
        answer = self.hub.answer

        def rerun(method, path, query, body):
            status, data = answer(method, path, query, body)
            if path == "actions/workflows/ci.yml/runs" and job.RECORD in self.hub.said(1):
                runs = data["workflow_runs"]
                runs.append(dict(runs[0], id=2, status="in_progress", conclusion=None))
            return status, data

        self.hub.answer = rerun
        self.refused(pull, "is running", "waiting")
        self.assertFalse(self.hub.statuses)
        self.assertNotIn("Merged by the listing job", self.hub.said(1))

    def test_required_check_must_belong_to_latest_attempt(self) -> None:
        pull = self.propose(paused)
        answer = self.hub.answer

        def rerun(method, path, query, body):
            status, data = answer(method, path, query, body)
            if path == "actions/workflows/ci.yml/runs" and data["workflow_runs"]:
                data["workflow_runs"][0]["run_attempt"] = 2
            if path == "actions/runs/1/attempts/2/jobs":
                _, data = answer(method, "actions/runs/1/attempts/1/jobs", query, body)
                data["jobs"][0]["check_run_url"] = f"{self.hub.url}/repos/{fake_hub.REPO}/check-runs/2"
            return status, data

        self.hub.answer = rerun
        self.refused(pull, "is missing", "waiting")
        self.assertFalse(self.hub.statuses)

    def test_stop_during_status_submission(self) -> None:
        pull = self.propose(paused)
        head = pull["head"]["sha"]
        self.hub.after_success = lambda: pull["labels"].append({"name": job.STOP})
        self.refused(pull, job.STOP)
        self.assertNotIn("Merged by the listing job", self.hub.said(1))
        self.assertNotIn(head, self.hub.counted)
        self.assertEqual([s["state"] for s in self.hub.statuses[head]], ["error", "success"])

    def test_failed_rerun_during_status_submission(self) -> None:
        pull = self.propose(paused)
        head = pull["head"]["sha"]
        self.hub.after_success = lambda: self.hub.checks.update({head: "failure"})
        self.refused(pull, "is failed")
        self.assertNotIn(head, self.hub.counted)

    def test_replacement_pull_with_same_head_cannot_authorize_merge(self) -> None:
        pull = self.propose(paused)
        head = pull["head"]["sha"]

        def replace():
            pull["state"] = "closed"
            self.hub.open(job.BRANCH, head)

        self.hub.after_success = replace
        self.assertEqual(self.run_job(), "waiting")
        self.assertNotIn(head, self.hub.counted)
        self.assertNotIn('"event":"listed"', self.hub.said(1))
        self.assertFalse(any(write.startswith("PUT pulls/") for write in self.hub.writes))

    def test_main_moved(self) -> None:
        pull = self.propose(paused)
        self.hub.main = "2" * 40
        self.assertEqual(self.run_job(), "waiting")
        self.assertFalse(pull["merged"])

    def test_changes_while_the_checks_run(self) -> None:
        pull = self.propose(paused)
        start = Hub.wait_for_checks
        self.addCleanup(setattr, Hub, "wait_for_checks", start)
        for change, result in ((lambda: pull["head"].update(sha="3" * 40), "waiting"), (lambda: pull["labels"].append({"name": "no-auto-merge"}), "refused")):
            before = dict(pull["head"])
            Hub.wait_for_checks = lambda *a, change=change, **k: change() or "passed"
            self.assertEqual(self.run_job(), result)
            self.assertNotIn("PUT pulls/1/merge", self.hub.writes)
            pull["head"] = before

    def test_an_old_base(self) -> None:
        pull = self.propose(paused)
        self.git("checkout", "-q", "main")
        (self.origin / "README.md").write_text("newer")
        self.hub.main = self.commit()
        subprocess.run(["git", "-C", str(self.main), "pull", "-q"], check=True)
        self.refused(pull, "not based on the newest main", "waiting")

    def test_no_record_no_merge(self) -> None:
        pull = self.propose(paused)
        self.hub.fail = {"POST issues/1/comments"}
        with self.assertRaises(job.HubError):
            self.run_job()
        self.assertFalse(pull["merged"])
        self.assertNotIn("PUT pulls/1/merge", self.hub.writes)

    def test_github_refuses_the_merge(self) -> None:
        pull = self.propose(paused)
        head = pull["head"]["sha"]
        self.hub.refuse_merge = 405
        self.assertEqual(self.run_job(), "refused")
        self.assertFalse(pull["merged"])
        self.assertNotIn("Merged by the listing job", self.hub.said(1))
        self.assertIn("did not accept the merge", self.hub.said(1))
        self.assertNotIn(head, self.hub.counted)
        self.assertEqual([s["state"] for s in self.hub.statuses[head]], ["error", "success"])

        self.hub.refuse_merge = 0
        self.hub.checks[head] = "failure"
        self.assertEqual(self.run_job(), "refused")
        self.assertIn("is failed", self.hub.said(1))
        self.assertEqual(self.hub.writes.count("PUT pulls/1/merge"), 1)
        self.assertNotIn(head, self.hub.counted)

    def test_running_rerun_invalidates_success_left_by_interrupted_job(self) -> None:
        pull = self.propose(paused)
        head = pull["head"]["sha"]
        Hub(fake_hub.REPO, "t", self.hub.url).count_checks(head)
        self.assertIn(head, self.hub.counted)
        self.hub.checks[head] = "running"
        self.refused(pull, "is running", "waiting")
        self.assertNotIn(head, self.hub.counted)

    def test_nothing_open(self) -> None:
        self.assertEqual(self.run_job(), "waiting")


if __name__ == "__main__":
    unittest.main()
