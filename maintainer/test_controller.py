from __future__ import annotations

import json
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from maintainer.controller import AuthError, Controller


class ControllerTests(unittest.TestCase):
    def make_controller(self) -> tuple[Controller, Path]:
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        state = Path(temporary.name)
        return Controller({"repo": "example/spare-cycles", "state_dir": str(state), "github_login": "bot"}), state

    def test_daily_agent_cap_is_persistent(self) -> None:
        controller, state = self.make_controller()
        controller.config["max_agent_jobs_per_day"] = 2
        controller.agent_slot()
        controller.agent_slot()
        with self.assertRaisesRegex(Exception, "daily confined-agent cap"):
            controller.agent_slot()
        saved = json.loads((state / "state.json").read_text())
        self.assertEqual(saved["agent_jobs"], 2)

    @mock.patch("maintainer.controller.agent.review")
    def test_review_pair_never_starts_with_one_slot_left(self, review: mock.Mock) -> None:
        controller, _ = self.make_controller()
        controller.config["max_agent_jobs_per_day"] = 6
        controller.reset_daily_cap()
        controller.state["agent_jobs"] = 5
        controller.save()
        sha = "f" * 40
        controller.changed_files = mock.Mock(return_value=[{"filename": "README.md", "changes": 1}])
        controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
        controller.required_check_passed = mock.Mock(return_value=True)
        controller.gh_json = mock.Mock(return_value={
            "headRefOid": sha, "baseRefOid": "e" * 40, "mergeStateStatus": "CLEAN"
        })
        self.assertFalse(controller.review_pr({
            "number": 10, "headRefOid": sha, "isDraft": False, "labels": [], "title": "budget"
        }))
        review.assert_not_called()
        self.assertEqual(controller.state["agent_jobs"], 5)

    def test_auth_preflight_rejects_wrong_identity(self) -> None:
        controller, _ = self.make_controller()
        controller.run = mock.Mock(side_effect=["", '{"login":"someone-else"}'])
        with self.assertRaises(AuthError):
            controller.auth_preflight()

    def test_paginated_changed_files_are_flattened(self) -> None:
        controller, _ = self.make_controller()
        controller.run = mock.Mock(return_value=json.dumps([
            [{"filename": "app/a.go", "status": "modified", "changes": 2, "patch": "ignored"}],
            [{"filename": "app/b.go", "status": "added", "changes": 4}],
        ]))
        self.assertEqual(controller.changed_files(4), [
            {"filename": "app/a.go", "status": "modified", "changes": 2, "additions": None, "deletions": None, "patch": "ignored"},
            {"filename": "app/b.go", "status": "added", "changes": 4, "additions": None, "deletions": None, "patch": None},
        ])

    def test_high_risk_pr_never_reaches_ci_or_agent(self) -> None:
        controller, _ = self.make_controller()
        controller.changed_files = mock.Mock(return_value=[{"filename": ".github/workflows/ci.yml"}])
        controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
        controller.labels = mock.Mock()
        controller.comment_once = mock.Mock()
        controller.required_check_passed = mock.Mock(side_effect=AssertionError("must not query CI"))
        handled = controller.review_pr({
            "number": 7, "headRefOid": "a" * 40, "isDraft": False, "labels": [], "title": "unsafe"
        })
        self.assertTrue(handled)
        controller.labels.assert_called_once_with(7, "human-review-required")

    def test_already_escalated_pr_does_not_starve_queue(self) -> None:
        controller, _ = self.make_controller()
        controller.changed_files = mock.Mock(side_effect=AssertionError("must skip escalated PR"))
        self.assertFalse(controller.review_pr({
            "number": 17, "headRefOid": "8" * 40, "isDraft": False,
            "labels": [{"name": "human-review-required"}],
        }))

    @mock.patch("maintainer.controller.agent.review")
    def test_low_risk_merge_needs_two_fresh_approvals_on_same_sha(self, review: mock.Mock) -> None:
        controller, _ = self.make_controller()
        controller.dry_run = True
        sha = "b" * 40
        controller.changed_files = mock.Mock(return_value=[{"filename": "README.md", "changes": 3}])
        controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
        controller.required_check_passed = mock.Mock(return_value=True)
        controller.checkout_sha = mock.Mock()
        controller.auth_preflight = mock.Mock()
        controller.agent_slot = mock.Mock()
        controller.gh_json = mock.Mock(return_value={
            "headRefOid": sha, "baseRefOid": "c" * 40, "mergeStateStatus": "CLEAN"
        })
        review.side_effect = [
            {"verdict": "approve", "summary": "correctness ok", "findings": []},
            {"verdict": "approve", "summary": "security ok", "findings": []},
        ]
        handled = controller.review_pr({
            "number": 8, "headRefOid": sha, "isDraft": False, "labels": [], "title": "safe", "body": "",
            "author": {"login": "contributor"}, "url": "https://example.invalid/pr/8",
        })
        self.assertTrue(handled)
        self.assertEqual(review.call_count, 2)
        self.assertEqual(controller.required_check_passed.call_count, 2)
        self.assertIn('"changed_files"', review.call_args_list[0].args[1])
        self.assertIn('"base_sha"', review.call_args_list[0].args[1])

    @mock.patch("maintainer.controller.agent.review")
    def test_routine_code_needs_three_fresh_approvals(self, review: mock.Mock) -> None:
        controller, _ = self.make_controller()
        controller.dry_run = True
        sha = "1" * 40
        controller.changed_files = mock.Mock(return_value=[{"filename": "app/project.go", "changes": 3}])
        controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
        controller.required_check_passed = mock.Mock(return_value=True)
        controller.checkout_sha = mock.Mock()
        controller.auth_preflight = mock.Mock()
        controller.agent_slot = mock.Mock()
        controller.gh_json = mock.Mock(return_value={
            "headRefOid": sha, "baseRefOid": "2" * 40, "mergeStateStatus": "CLEAN"
        })
        review.return_value = {"verdict": "approve", "summary": "ok", "findings": []}
        handled = controller.review_pr({
            "number": 12, "headRefOid": sha, "isDraft": False, "labels": [], "title": "routine", "body": ""
        })
        self.assertTrue(handled)
        self.assertEqual(review.call_count, 3)
        self.assertIn("test integrity", review.call_args_list[2].args[2])

    def test_agent_pull_behind_main_is_updated_without_review(self) -> None:
        controller, _ = self.make_controller()
        controller.dry_run = True
        sha = "3" * 40
        controller.changed_files = mock.Mock(return_value=[{"filename": "README.md", "changes": 1}])
        controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
        controller.required_check_passed = mock.Mock(return_value=True)
        controller.gh_json = mock.Mock(return_value={
            "headRefOid": sha, "baseRefOid": "4" * 40, "mergeStateStatus": "BEHIND"
        })
        self.assertTrue(controller.review_pr({
            "number": 13, "headRefOid": sha, "isDraft": False,
            "labels": [{"name": "agent:auto-merge"}], "headRefName": "agent/issue-13"
        }))

    @mock.patch("maintainer.controller.agent.review")
    def test_rejected_agent_pull_is_sent_to_confined_repair(self, review: mock.Mock) -> None:
        controller, _ = self.make_controller()
        sha = "5" * 40
        pull = {
            "number": 15, "headRefOid": sha, "headRefName": "agent/issue-15", "isDraft": False,
            "labels": [{"name": "agent:auto-merge"}], "title": "agent change", "body": ""
        }
        controller.changed_files = mock.Mock(return_value=[{"filename": "README.md", "changes": 1}])
        controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
        controller.required_check_passed = mock.Mock(return_value=True)
        controller.checkout_sha = mock.Mock()
        controller.auth_preflight = mock.Mock()
        controller.agent_slot = mock.Mock()
        controller.labels = mock.Mock()
        controller.comment_once = mock.Mock()
        controller.repair_agent_pull = mock.Mock(return_value=True)
        controller.gh_json = mock.Mock(return_value={
            "headRefOid": sha, "baseRefOid": "6" * 40, "mergeStateStatus": "CLEAN"
        })
        review.side_effect = [
            {"verdict": "request_changes", "summary": "fix it", "findings": []},
            {"verdict": "approve", "summary": "secure", "findings": []},
        ]
        self.assertTrue(controller.review_pr(pull))
        controller.repair_agent_pull.assert_called_once()

    def test_pending_repair_runs_before_repeat_review(self) -> None:
        controller, _ = self.make_controller()
        sha = "7" * 40
        reviews = [{"verdict": "request_changes", "summary": "fix", "findings": []}]
        controller.state.setdefault("pending_repairs", {})["16"] = {"sha": sha, "reviews": reviews}
        controller.repair_agent_pull = mock.Mock(return_value=True)
        pull = {
            "number": 16, "headRefOid": sha, "headRefName": "agent/issue-16", "isDraft": False,
            "labels": [{"name": "agent:auto-merge"}],
        }
        self.assertTrue(controller.review_pr(pull))
        controller.repair_agent_pull.assert_called_once_with(pull, sha, reviews)

    @mock.patch("maintainer.controller.agent.triage")
    def test_clear_public_issue_is_queued_by_confined_triage(self, triage: mock.Mock) -> None:
        controller, _ = self.make_controller()
        controller.agent_slots_available = mock.Mock(return_value=True)
        controller.agent_slot = mock.Mock()
        controller.auth_preflight = mock.Mock()
        controller.labels = mock.Mock()
        controller.comment_once = mock.Mock()
        triage.return_value = {
            "eligible": True, "summary": "clear bug", "routine_scope": "product-code", "missing_evidence": []
        }
        handled = controller.triage_issue({
            "number": 14, "title": "bug", "body": "steps", "labels": [{"name": "bug"}]
        })
        self.assertTrue(handled)
        controller.labels.assert_called_once_with(14, "agent:ready")

    @mock.patch("maintainer.controller.agent.review")
    def test_behind_pr_is_not_reviewed(self, review: mock.Mock) -> None:
        controller, _ = self.make_controller()
        sha = "d" * 40
        controller.changed_files = mock.Mock(return_value=[{"filename": "README.md", "changes": 1}])
        controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
        controller.required_check_passed = mock.Mock(return_value=True)
        controller.gh_json = mock.Mock(return_value={
            "headRefOid": sha, "baseRefOid": "e" * 40, "mergeStateStatus": "BEHIND"
        })
        handled = controller.review_pr({
            "number": 9, "headRefOid": sha, "isDraft": False, "labels": [], "title": "behind"
        })
        self.assertFalse(handled)
        review.assert_not_called()

    def test_review_checkout_removes_all_git_metadata(self) -> None:
        controller, _ = self.make_controller()
        with tempfile.TemporaryDirectory() as directory:
            checkout = Path(directory)
            (checkout / ".git/logs").mkdir(parents=True)
            (checkout / ".git/logs/HEAD").write_text("private reflog")
            controller.remove_git_metadata(checkout, keep_repository=False)
            self.assertFalse((checkout / ".git").exists())

    def test_editing_worker_cannot_see_git_metadata(self) -> None:
        controller, _ = self.make_controller()
        with tempfile.TemporaryDirectory() as directory:
            checkout = Path(directory) / "repo"
            metadata = Path(directory) / "metadata"
            (checkout / ".git/logs").mkdir(parents=True)
            (checkout / ".git/config").write_text("private")
            controller.detach_git_metadata(checkout, metadata)
            self.assertFalse((checkout / ".git").exists())
            controller.restore_git_metadata(checkout, metadata)
            self.assertEqual((checkout / ".git/config").read_text(), "private")

    def test_only_the_owners_own_work_is_trusted(self) -> None:
        controller, _ = self.make_controller()
        controller.config.update(github_login="owner", full_auto=True)
        mine = {"author": {"login": "owner"}, "isCrossRepository": False, "headRefName": "fix/x"}
        self.assertTrue(controller.owns_pull(mine))
        self.assertFalse(controller.owns_pull({**mine, "author": {"login": "stranger"}}))
        self.assertFalse(controller.owns_pull({**mine, "isCrossRepository": True}))
        self.assertFalse(controller.owns_pull({"author": {"login": "owner"}, "headRefName": "fix/x"}))
        # An agent's branch built from a stranger's issue carries the stranger's words.
        controller.gh_json = mock.Mock(return_value={"author": {"login": "stranger"}})
        self.assertFalse(controller.owns_pull({**mine, "headRefName": "agent/issue-4"}))
        controller.config["full_auto"] = False
        self.assertFalse(controller.owns_pull(mine))

    @mock.patch("maintainer.controller.agent.review")
    def test_low_findings_hold_up_outsiders_but_not_the_owner(self, review: mock.Mock) -> None:
        sha = "9" * 40
        review.return_value = {"verdict": "request_changes", "summary": "nit", "findings": [{"severity": "low"}]}
        for trusted, merges in ((True, True), (False, False)):
            controller, _ = self.make_controller()
            controller.dry_run = True
            controller.owns_pull = mock.Mock(return_value=trusted)
            controller.changed_files = mock.Mock(return_value=[{"filename": "README.md", "changes": 1}])
            controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
            controller.required_check_passed = mock.Mock(return_value=True)
            controller.checkout_sha = mock.Mock()
            controller.auth_preflight = mock.Mock()
            controller.agent_slot = mock.Mock()
            controller.labels = mock.Mock()
            controller.comment_once = mock.Mock()
            controller.log = mock.Mock()
            controller.gh_json = mock.Mock(return_value={
                "headRefOid": sha, "baseRefOid": "a" * 40, "mergeStateStatus": "CLEAN"
            })
            controller.review_pr({"number": 3, "headRefOid": sha, "isDraft": False, "labels": [], "title": "t"})
            events = [call.args[0] for call in controller.log.call_args_list]
            self.assertEqual("dry_run_merge" in events, merges, events)

    def conflicted_repository(self, root: Path) -> tuple[str, dict[str, str]]:
        """A local stand-in for GitHub whose branch agent/issue-5 conflicts with main; returns its head and env."""
        origin, work = root / "origin.git", root / "work"
        def git(*arguments: str, cwd: Path = work) -> str:
            return subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", *arguments],
                                  cwd=cwd, check=True, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE).stdout.strip()
        git("init", "-q", "--bare", "-b", "main", str(origin), cwd=root)
        git("clone", "-q", str(origin), str(work), cwd=root)
        git("checkout", "-q", "-b", "main")
        (work / "README.md").write_text("start\n")
        git("add", "."), git("commit", "-qm", "start"), git("push", "-q", "origin", "main")
        git("checkout", "-q", "-b", "agent/issue-5")
        (work / "README.md").write_text("branch\n")
        git("commit", "-qam", "branch"), git("push", "-q", "origin", "agent/issue-5")
        head = git("rev-parse", "HEAD")
        git("checkout", "-q", "main")
        (work / "README.md").write_text("main\n")
        git("commit", "-qam", "main"), git("push", "-q", "origin", "main")
        return head, {"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": f"url.{origin}.insteadOf",
                      "GIT_CONFIG_VALUE_0": "https://github.com/example/spare-cycles.git"}

    def test_conflicting_pull_is_merged_with_main_by_a_worker(self) -> None:
        def resolve(checkout: Path, _context: str, *, trusted: bool) -> dict[str, object]:
            self.assertIn("<<<<<<<", (checkout / "README.md").read_text())
            (checkout / "README.md").write_text("main and branch\n")
            return {"result": "changed"}
        def give_up(_checkout: Path, _context: str, *, trusted: bool) -> dict[str, object]:
            return {"result": "changed"}
        for worker, resolved in ((resolve, True), (give_up, False)):
            with self.subTest(resolved=resolved), tempfile.TemporaryDirectory() as directory:
                head, env = self.conflicted_repository(Path(directory))
                controller, _ = self.make_controller()
                controller.changed_files = mock.Mock(return_value=[{"filename": "README.md", "changes": 1}])
                controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
                controller.gh_json = mock.Mock(return_value={"mergeStateStatus": "DIRTY"})
                controller.required_check_passed = mock.Mock(side_effect=AssertionError("no checks run on a conflict"))
                controller.auth_preflight = mock.Mock()
                controller.remove_labels = mock.Mock()
                pull = {"number": 5, "headRefOid": head, "headRefName": "agent/issue-5", "isDraft": False,
                        "labels": [{"name": "agent:auto-merge"}]}
                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=worker):
                    self.assertTrue(controller.review_pr(pull))
                def show(what: str) -> str:
                    return subprocess.run(["git", "show", what], cwd=Path(directory) / "origin.git", check=True, text=True,
                                          stdout=subprocess.PIPE).stdout
                self.assertEqual(show("agent/issue-5:README.md"), "main and branch\n" if resolved else "branch\n")
                if resolved:  # a real merge, so GitHub no longer sees a conflict
                    self.assertEqual(show("agent/issue-5^2:README.md"), "main\n")
                self.assertEqual(controller.state.get("repairs", {}), {})

    def test_oldest_pull_goes_first(self) -> None:
        controller, _ = self.make_controller()
        controller.auth_preflight = mock.Mock()
        controller.gh_json = mock.Mock(side_effect=[[{"number": 9}, {"number": 4}], []])
        controller.review_pr = mock.Mock(return_value=False)
        controller.once()
        self.assertEqual([call.args[0]["number"] for call in controller.review_pr.call_args_list], [4, 9])


if __name__ == "__main__":
    unittest.main()
