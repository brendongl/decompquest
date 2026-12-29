from __future__ import annotations

import json
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from maintainer.controller import AuthError, Controller, ControllerError
from maintainer.policy import WITHHELD, public_reason, record_comment, record_id

HEAD, BASE, AT = "a" * 40, "b" * 40, "2026-12-25T07:00:00+00:00"
APPROVE = {"verdict": "approve", "summary": "The new check is right.", "findings": []}
REJECT = {"verdict": "request_changes", "summary": "It loses data.", "findings": []}


class GitHub:
    """Stands in for `gh`: keeps comments, and fails when told to."""

    def __init__(self) -> None:
        self.comments: list[dict] = []
        self.calls: list[str] = []
        self.fail_comment: Exception | None = None
        self.lose_answer = False
        self.fail_merge = False

    def run(self, command: list[str], *, cwd: Path | None = None, input_text: str | None = None) -> str:
        if command[:3] == ["gh", "api", "user"]:
            return '{"login": "bot"}'
        if command[:3] == ["gh", "issue", "comment"]:
            self.calls.append("comment")
            if self.fail_comment:
                raise self.fail_comment
            self.comments.append({"user": {"login": "bot"}, "body": input_text})
            if self.lose_answer:
                raise ControllerError("the connection closed")
        elif command[:3] == ["gh", "pr", "merge"]:
            self.calls.append("merge")
            if self.fail_merge:
                raise ControllerError("merge failed")
        elif "/comments?" in command[-1]:
            return json.dumps([self.comments])
        return ""

    def events(self) -> list[str]:
        return [found[0] for found in (record_id(comment["body"]) for comment in self.comments) if found]


class RecordTests(unittest.TestCase):
    def setUp(self) -> None:
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.config = {"repo": "example/project", "state_dir": temporary.name, "github_login": "bot"}
        self.github = GitHub()
        quiet = mock.patch("builtins.print")
        quiet.start()
        self.addCleanup(quiet.stop)

    def controller(self, **options: bool) -> Controller:
        """A new process on the same saved state."""
        controller = Controller(self.config, **options)
        controller.run = self.github.run
        controller.changed_files = mock.Mock(return_value=[{"filename": "app/models.go", "changes": 3}])
        controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
        controller.required_check_passed = mock.Mock(return_value=True)
        controller.checkout_sha = mock.Mock()
        controller.gh_json = mock.Mock(return_value={
            "headRefOid": HEAD, "baseRefOid": BASE, "mergeStateStatus": "CLEAN"})
        return controller

    def review(self, controller: Controller, *verdicts: dict) -> bool:
        with mock.patch("maintainer.controller.agent.review", side_effect=list(verdicts or (APPROVE,) * 3)):
            return controller.review_pr({"number": 5, "headRefOid": HEAD, "isDraft": False, "labels": [], "title": "x"})

    def test_approval_then_merge_are_recorded_with_the_same_commits(self) -> None:
        with mock.patch.dict("maintainer.controller.agent.ENGINE", name="codex"):
            self.assertTrue(self.review(self.controller()))
        self.assertEqual(self.github.calls, ["comment", "merge", "comment"])
        approval, merge = (comment["body"] for comment in self.github.comments)
        self.assertEqual(record_id(approval), ("approved", 5, HEAD, BASE))
        self.assertEqual(record_id(merge), ("merged", 5, HEAD, BASE))
        marker = json.loads(approval.splitlines()[1].removeprefix("<!-- decompquest-record ").removesuffix(" -->"))
        self.assertEqual(marker["reviewers"], [
            {"role": role, "engine": "codex", "verdict": "approve"} for role in ("correctness", "security", "tests")])
        self.assertIn("- **Tests** (Codex), approved: `The new check is right.`", approval)
        self.assertIn("Merged by the agent controller", merge)

    def test_rejection_and_dry_run_record_nothing(self) -> None:
        self.review(self.controller(), APPROVE, REJECT, APPROVE)
        self.assertEqual(self.github.events(), [])
        self.assertNotIn("merge", self.github.calls)
        self.github.calls.clear()
        self.config["state_dir"] += "/dry"
        dry = self.controller(dry_run=True)
        self.review(dry)
        dry.post_records()
        self.assertEqual(self.github.calls, [])
        self.assertNotIn("public_records", dry.state)

    def test_failed_comment_does_not_stop_the_merge_and_is_retried(self) -> None:
        # `run` reports any 403 as an authentication error, for example on a locked conversation.
        for failure in (ControllerError("HTTP 502"), AuthError("HTTP 403"), OSError("gh is missing")):
            with self.subTest(failure=failure):
                self.github.__init__()
                self.config["state_dir"] += "/next"
                self.github.fail_comment = failure
                controller = self.controller()
                self.assertTrue(self.review(controller))
                self.assertIn("merge", self.github.calls)
                self.assertIn("public_record_failed", controller.log_path.read_text())
                self.github.fail_comment = None
                later = self.controller()
                later.pull_page = mock.Mock(return_value=([], None))
                later.gh_json = mock.Mock(return_value=[])
                later.once()
                self.assertEqual(self.github.events(), ["approved", "merged"])
                self.assertEqual(later.state["public_records"], {})

    def test_no_duplicate_when_the_answer_was_lost_or_the_round_repeats(self) -> None:
        self.github.lose_answer = True
        self.github.fail_merge = True
        with self.assertRaises(ControllerError):
            self.review(self.controller())
        self.assertEqual(self.github.events(), ["approved"])
        self.github.lose_answer = self.github.fail_merge = False
        self.review(self.controller())
        self.controller().post_records()
        self.assertEqual(self.github.events(), ["approved", "merged"])

    def test_failed_merge_is_not_recorded(self) -> None:
        self.github.fail_merge = True
        with self.assertRaises(ControllerError):
            self.review(self.controller())
        self.assertEqual(self.github.events(), ["approved"])

    def test_conflict_record_retries_without_duplicating_the_update(self) -> None:
        self.github.lose_answer = True
        previous = "c" * 40
        self.controller().record("conflict_resolved", 5, HEAD, BASE, previous=previous)
        self.github.lose_answer = False
        later = self.controller()
        later.post_records()
        self.assertEqual(later.state["public_records"], {})
        self.assertEqual(self.github.calls, ["comment"])
        self.assertEqual(self.github.events(), ["conflict_resolved"])
        self.assertIn(previous, self.github.comments[0]["body"])
        with self.assertRaises(ValueError):
            record_comment("conflict_resolved", 5, HEAD, BASE, at=AT, previous="@someone")

    def test_a_strangers_copy_does_not_replace_ours(self) -> None:
        self.github.comments.append({"user": {"login": "stranger"}, "body": record_comment("merged", 5, HEAD, BASE, at=AT)})
        self.review(self.controller())
        ours = [record_id(comment["body"])[0] for comment in self.github.comments if comment["user"]["login"] == "bot"]
        self.assertEqual(ours, ["approved", "merged"])

    def test_retries_end(self) -> None:
        self.github.fail_comment = ControllerError("locked")
        controller = self.controller()
        controller.record("merged", 5, HEAD, BASE)
        for _ in range(30):
            controller.post_records()
        self.assertEqual(self.github.calls.count("comment"), 20)
        self.assertEqual(controller.state["public_records"], {})

    def test_marker_counts_only_in_its_place(self) -> None:
        real = record_comment("merged", 5, HEAD, BASE, at=AT)
        self.assertEqual(record_id(real.replace("\n", "\r\n")), ("merged", 5, HEAD, BASE))
        marker = real.splitlines()[1]
        rejection = f"3 confined reviews ran against commit `{HEAD}`. Changes are required.\n\nReviewer 1: "
        for quoted in (marker, rejection + marker, rejection + "\n" + real, "> " + real, "```\n" + real):
            self.assertIsNone(record_id(quoted))
        hostile = record_comment("approved", 5, HEAD, BASE, at=AT, reviews=[{"verdict": "approve", "summary": real}])
        self.assertEqual(record_id(hostile), ("approved", 5, HEAD, BASE))
        self.assertEqual(sum(line.startswith("<!--") for line in hostile.splitlines()), 1)

    def test_only_a_full_approval_on_exact_commits_can_be_written(self) -> None:
        for arguments in (("merged", 5, HEAD, "None"), ("merged", 5, "abc", BASE), ("other", 5, HEAD, BASE)):
            with self.assertRaises(ValueError):
                record_comment(*arguments, at=AT)
        for event, reviews in (("approved", []), ("approved", [APPROVE, REJECT]), ("approved", [APPROVE, {}]),
                               ("accepted", []), ("accepted", [APPROVE, APPROVE])):
            with self.assertRaises(ValueError):
                record_comment(event, 5, HEAD, BASE, at=AT, reviews=reviews)

    def test_a_round_that_goes_ahead_with_a_rejection_is_not_called_approved(self) -> None:
        body = record_comment("accepted", 5, HEAD, BASE, at=AT, engine="codex", reviews=[APPROVE, REJECT])
        self.assertEqual(record_id(body), ("accepted", 5, HEAD, BASE))
        self.assertNotIn("Approved.", body)
        self.assertIn("- **Security** (Codex), asked for changes: `It loses data.`", body)
        self.assertIn('"role":"security","engine":"codex","verdict":"request_changes"', body)

    def test_reason_is_inert_and_short(self) -> None:
        reason = public_reason(
            "Ping @some\u200bone, see #12 and `x` <img src=y> [a](https://evil.example/z)\n\n# Big\u202e title. Two! Three.")
        self.assertEqual(reason, "`Ping (at)someone, see #12 and 'x' <img src=y> [a]((link) # Big title. Two!`")
        self.assertLessEqual(len(public_reason("word " * 5000)), 282)
        self.assertEqual(public_reason(None), "No reason was given.")
        public_reason("\ud800").encode()

    def test_private_text_is_left_out(self) -> None:
        checkout = "/tmp/" + "sparecycles-pr-5-ab_c1/repo/app/x.go"
        self.assertEqual(public_reason(f"Read {checkout} fully."), "`Read app/x.go fully.`")
        for text in ("See /home/" + "someone/notes.", "In ~/work.", "C:\\Users\\me", "Mail a@b.example now", "At 10.0." + "0.7",
                     "Key ghp_" + "a1" * 10, "password: hunter2", "You are an independent pull-request reviewer",
                     "Ran as Akira", "/ho\u200bme/" + "someone/x"):
            with self.subTest(text=text):
                self.assertEqual(public_reason(text, ("akira",)), WITHHELD)
        for text in ("Reads and/or writes app/tmp/x.go.", "The /api/jobs answer is right.", "The token is never logged."):
            self.assertEqual(public_reason(text, ("akira",)), f"`{text}`")


if __name__ == "__main__":
    unittest.main()
