from __future__ import annotations

import json
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from maintainer import agent
from maintainer.controller import AuthError, Controller, ControllerError
from maintainer.policy import WITHHELD, record_id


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
        self.assertIn("- protected path: `.github/workflows/ci.yml`", controller.comment_once.call_args.args[2])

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
        controller.changed_files = mock.Mock(return_value=[{"filename": "app/models.go", "changes": 3}])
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

    def test_builder_risk_comment_sanitizes_literal_filenames(self) -> None:
        controller, root = self.make_controller()
        _, env = self.conflicted_repository(root)
        controller.auth_preflight = mock.Mock()
        controller.labels = mock.Mock()
        controller.comment_once = mock.Mock()

        def build(checkout, *_args, **_kwargs):
            directory = checkout / "maintainer"
            directory.mkdir()
            (directory / "notes\n@team `code` [link](url)").touch()
            (directory / "private\ntoken=example").touch()
            return {"result": "changed"}

        with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.build", side_effect=build):
            self.assertTrue(controller.implement_issue({"number": 6}))
        controller.labels.assert_called_once_with(6, "human-review-required", "agent:blocked")
        controller.comment_once.assert_called_once()
        self.assertEqual(controller.comment_once.call_args.args[2].splitlines()[2:], [
            "- protected path: `maintainer/notes (at)team 'code' [link](url)`",
            "- protected path: " + WITHHELD,
        ])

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
    def test_small_findings_hold_up_outsiders_but_not_the_owner_for_ever(self, review: mock.Mock) -> None:
        sha = "9" * 40
        for trusted, severity, repaired, merges in (
                (True, "low", 0, True), (False, "low", 0, False),
                # Rounds have to end: after two repairs a medium remark no longer blocks the owner's work. High always does.
                (True, "medium", 1, False), (True, "medium", 2, True), (True, "high", 3, False), (False, "medium", 3, False)):
            review.return_value = {"verdict": "request_changes", "summary": "nit", "findings": [{"severity": severity}]}
            controller, _ = self.make_controller()
            controller.state["repairs"] = {"3": repaired}
            controller.repair_agent_pull = mock.Mock(return_value=True)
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

    def conflicted_repository(self, root: Path, name: str = "README.md", *, mixed: bool = False,
                              main_change: str = "conflict", width: int = 7, prefix: str = "") -> tuple[str, dict[str, str]]:
        """A local stand-in for GitHub with a configurable main branch and an agent/issue-5 head."""
        origin, work = root / "origin.git", root / "work"
        def git(*arguments: str, cwd: Path = work) -> str:
            return subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", *arguments],
                                  cwd=cwd, check=True, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE).stdout.strip()
        git("init", "-q", "--bare", "-b", "main", str(origin), cwd=root)
        git("clone", "-q", str(origin), str(work), cwd=root)
        git("checkout", "-q", "-b", "main")
        target = work / name
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(prefix + "start\n")
        if width != 7:
            (work / ".gitattributes").write_text(f"*.md conflict-marker-size={width}\n")
        if mixed:
            (work / "deleted.md").write_text("original\n")
        git("add", "."), git("commit", "-qm", "start"), git("push", "-q", "origin", "main")
        git("checkout", "-q", "-b", "agent/issue-5")
        target.write_text(prefix + "branch\n")
        if mixed:
            (work / "deleted.md").write_text("edited\n")
        git("commit", "-qam", "branch"), git("push", "-q", "origin", "agent/issue-5")
        head = git("rev-parse", "HEAD")
        git("checkout", "-q", "main")
        if main_change != "none":
            if main_change == "conflict":
                target.write_text(prefix + "main\n")
            if mixed:
                (work / "deleted.md").unlink()
            (work / "from-main.md").write_text("keep this change\n")
            git("add", "."), git("commit", "-qam", "main"), git("push", "-q", "origin", "main")
        return head, {"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": f"url.{origin}.insteadOf",
                      "GIT_CONFIG_VALUE_0": "https://github.com/example/spare-cycles.git"}

    def dirty_pull(self, controller: Controller, head: str, name: str = "README.md", *, root: Path | None = None) -> dict:
        origin = (root or controller.state_dir) / "origin.git"
        main = subprocess.check_output(["git", "rev-parse", "main"], cwd=origin, text=True).strip() if origin.exists() else ""
        pull = {"number": 5, "headRefOid": head, "headRefName": "agent/issue-5", "isDraft": False,
                "isCrossRepository": False, "labels": [{"name": "agent:auto-merge"}]}
        controller.changed_files = mock.Mock(return_value=[{"filename": name, "changes": 1}])
        controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
        controller.gh_json = mock.Mock(return_value={**pull, "state": "OPEN", "mergeStateStatus": "DIRTY",
                                                     "baseRefName": "main", "baseRefOid": main})
        controller.required_check_passed = mock.Mock(side_effect=AssertionError("no checks run on a conflict"))
        controller.auth_preflight = mock.Mock()
        controller.remove_labels = mock.Mock()
        controller.labels = mock.Mock()
        controller.comment_once = mock.Mock()
        run = controller.run

        def local_run(command, **kwargs):
            if command[:2] == ["gh", "api"] and "/issues/5/comments?" in command[-1]:
                return "[[]]"
            if command[:4] == ["gh", "issue", "comment", "5"]:
                return ""
            self.assertEqual(command[0], "git")
            return run(command, **kwargs)

        controller.run = mock.Mock(side_effect=local_run)
        return pull

    def remote_head(self, root: Path) -> str:
        return subprocess.check_output(["git", "rev-parse", "agent/issue-5"], cwd=root / "origin.git", text=True).strip()

    def assert_conflict_audit(self, controller: Controller, root: Path, head: str) -> None:
        new = self.remote_head(root)
        main = subprocess.check_output(["git", "rev-parse", "main"], cwd=root / "origin.git", text=True).strip()
        entries = [json.loads(line) for line in controller.log_path.read_text().splitlines()]
        self.assertEqual([(e["old_sha"], e["main_sha"], e["new_sha"]) for e in entries
                          if e["event"] == "pr_conflict_resolved"], [(head, main, new)])
        comments = [call.kwargs["input_text"] for call in controller.run.call_args_list
                    if call.args[0][:4] == ["gh", "issue", "comment", "5"]]
        self.assertEqual(len(comments), 1)
        self.assertEqual(record_id(comments[0]), ("conflict_resolved", 5, new, main))
        for sha in (head, main, new):
            self.assertIn(f"`{sha}`", comments[0])
        pushes = [call.args[0] for call in controller.run.call_args_list if call.args[0][:2] == ["git", "push"]]
        self.assertEqual(len(pushes), 1)
        self.assertIn(f"--force-with-lease=refs/heads/agent/issue-5:{head}", pushes[0])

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
                pull = self.dirty_pull(controller, head, root=Path(directory))
                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=worker):
                    self.assertTrue(controller.review_pr(pull))
                controller.labels.assert_not_called()
                controller.comment_once.assert_not_called()
                def show(what: str) -> str:
                    return subprocess.run(["git", "show", what], cwd=Path(directory) / "origin.git", check=True, text=True,
                                          stdout=subprocess.PIPE).stdout
                self.assertEqual(show("agent/issue-5:README.md"), "main and branch\n" if resolved else "branch\n")
                if resolved:  # a real merge, so GitHub no longer sees a conflict
                    self.assert_conflict_audit(controller, Path(directory), head)
                    self.assertEqual(show("agent/issue-5^2:README.md"), "main\n")
                    self.assertEqual(show("agent/issue-5:from-main.md"), "keep this change\n")
                else:
                    self.assertFalse(any(call.args[0][0] == "gh" for call in controller.run.call_args_list))
                self.assertEqual(controller.state.get("repairs", {}), {})

    def test_dirty_release_branch_never_merges_main(self) -> None:
        controller, _ = self.make_controller()
        pull = self.dirty_pull(controller, "a" * 40)
        controller.gh_json.return_value["baseRefName"] = "release"
        controller.repair_agent_pull = mock.Mock()
        self.assertFalse(controller.review_pr(pull))
        self.assertIn("baseRefName", controller.gh_json.call_args.args[0][-1])
        controller.repair_agent_pull.assert_not_called()

    def test_dirty_already_current_branch_does_not_advance(self) -> None:
        controller, root = self.make_controller()
        head, env = self.conflicted_repository(root, main_change="none")
        pull = self.dirty_pull(controller, head)
        with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise") as worker:
            self.assertTrue(controller.review_pr(pull))
        worker.assert_not_called()
        self.assertEqual(self.remote_head(root), head)

    def test_clean_pending_merge_is_pushed_without_a_worker(self) -> None:
        controller, root = self.make_controller()
        head, env = self.conflicted_repository(root, main_change="clean")
        pull = self.dirty_pull(controller, head)
        with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise") as worker:
            self.assertTrue(controller.review_pr(pull))
        worker.assert_not_called()
        parents = subprocess.check_output(["git", "show", "-s", "--format=%P", self.remote_head(root)],
                                          cwd=root / "origin.git", text=True).split()
        main = subprocess.check_output(["git", "rev-parse", "main"], cwd=root / "origin.git", text=True).strip()
        self.assertEqual(parents, [head, main])
        self.assert_conflict_audit(controller, root, head)

    def test_conflict_lease_prevents_restoring_a_reset_or_deleted_branch(self) -> None:
        for delete in (False, True):
            with self.subTest(delete=delete):
                controller, root = self.make_controller()
                head, env = self.conflicted_repository(root)
                pull = self.dirty_pull(controller, head)
                origin = root / "origin.git"
                parent = subprocess.check_output(["git", "rev-parse", head + "^"], cwd=origin, text=True).strip()
                ref = "refs/heads/agent/issue-5"

                def reset(checkout, *_args, **_kwargs):
                    (checkout / "README.md").write_text("resolved\n")
                    # The GitHub view still reports the old head, so only the lease can stop the push.
                    args = ["-d", ref, head] if delete else [ref, parent, head]
                    subprocess.run(["git", "update-ref", *args], cwd=origin, check=True)
                    return {"result": "changed"}

                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=reset):
                    self.assertTrue(controller.review_pr(pull))
                self.assertEqual(subprocess.check_output(["git", "for-each-ref", "--format=%(objectname)", ref],
                                                         cwd=origin, text=True).strip(), "" if delete else parent)
                self.assertIn("pr_repair_stale", controller.log_path.read_text())
                self.assertNotIn("pr_conflict_resolved", controller.log_path.read_text())
                controller.remove_labels.assert_not_called()
                self.assertFalse(any(call.args[0][0] == "gh" for call in controller.run.call_args_list))

    def test_conflict_push_lost_response_still_records_success_once(self) -> None:
        controller, root = self.make_controller()
        head, env = self.conflicted_repository(root)
        pull = self.dirty_pull(controller, head)
        run = controller.run.side_effect

        def lose_response(command, **kwargs):
            output = run(command, **kwargs)
            if command[:2] == ["git", "push"]:
                raise ControllerError("lost response")
            return output

        def resolve(checkout, *_args, **_kwargs):
            (checkout / "README.md").write_text("resolved\n")
            return {"result": "changed"}

        controller.run.side_effect = lose_response
        with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=resolve):
            self.assertTrue(controller.review_pr(pull))
        self.assertNotEqual(self.remote_head(root), head)
        self.assert_conflict_audit(controller, root, head)
        controller.remove_labels.assert_called_once_with(5, "agent:changes-requested")

    def test_stale_conflict_failures_do_not_block_or_comment(self) -> None:
        for failure in ("blocked", "outside", "unsupported", "revision-cap", "repair-cap"):
            with self.subTest(failure=failure):
                controller, root = self.make_controller()
                head, env = self.conflicted_repository(root, mixed=failure == "unsupported")
                pull = self.dirty_pull(controller, head)
                initial = controller.gh_json.return_value
                if failure == "revision-cap":
                    controller.state["attempts"][f"pr:5:{head}"] = 3
                if failure == "repair-cap":
                    controller.state["conflict_repairs"] = {"5": 4}
                if failure not in ("blocked", "outside"):
                    controller.gh_json.side_effect = [initial, {**initial, "headRefOid": "0" * 40}]

                def fail(checkout, *_args, **_kwargs):
                    if failure == "outside":
                        initial["labels"] = [{"name": "no-auto-merge"}]
                        (checkout / "other.md").touch()
                        return {"result": "changed"}
                    initial["headRefOid"] = "0" * 40
                    return {"result": "blocked"}

                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=fail) as worker:
                    self.assertTrue(controller.review_pr(pull))
                self.assertEqual(worker.call_count, int(failure in ("blocked", "outside")))
                controller.labels.assert_not_called()
                controller.comment_once.assert_not_called()
                self.assertEqual(self.remote_head(root), head)

    def test_conflict_push_requires_fresh_eligibility(self) -> None:
        for change in ({"state": "CLOSED"}, {"isDraft": True}, {"isCrossRepository": True}, {"headRefName": "other"},
                       {"headRefOid": "0" * 40}, {"baseRefName": "release"}, {"baseRefOid": "1" * 40}, {"labels": []},
                       *({"labels": [{"name": "agent:auto-merge"}, {"name": label}]} for label in
                         ("agent:failed", "no-auto-merge", "agent:blocked", "human-review-required"))):
            with self.subTest(change=change):
                controller, root = self.make_controller()
                head, env = self.conflicted_repository(root, main_change="clean")
                pull = self.dirty_pull(controller, head)
                initial = controller.gh_json.return_value
                controller.gh_json.side_effect = [initial, {**initial, **change}]
                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise") as worker:
                    self.assertTrue(controller.review_pr(pull))
                worker.assert_not_called()
                self.assertEqual(self.remote_head(root), head)
                self.assertIn("pr_conflict_changed", controller.log_path.read_text())
                self.assertFalse(any(call.args[0][:2] == ["git", "push"] for call in controller.run.call_args_list))

    def test_conflict_worker_cannot_change_executable_mode(self) -> None:
        controller, root = self.make_controller()
        head, env = self.conflicted_repository(root)
        pull = self.dirty_pull(controller, head)

        def chmod(checkout, *_args, **_kwargs):
            path = checkout / "README.md"
            path.write_text("resolved\n")
            path.chmod(0o755)
            return {"result": "changed"}

        with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=chmod):
            self.assertTrue(controller.review_pr(pull))
        self.assertEqual(self.remote_head(root), head)
        self.assertIn("pr_conflict_mode_changed", controller.log_path.read_text())
        self.assertFalse(any(call.args[0][:2] == ["git", "commit"] for call in controller.run.call_args_list))

    def test_blocked_conflict_sanitizes_worker_and_filename_reasons(self) -> None:
        for reason, expected in (("Read /home/" + "someone/private @team [link](https://example.invalid)", WITHHELD),
                                 ("Ping @team `now` [link](https://example.invalid)", "(at)team"),
                                 ("symlink", "(at)team")):
            with self.subTest(reason=reason):
                controller, root = self.make_controller()
                name = "hello @team.md"
                head, env = self.conflicted_repository(root, name)
                pull = self.dirty_pull(controller, head, name)

                def blocked(checkout, *_args, **_kwargs):
                    if reason == "symlink":
                        (checkout / name).unlink()
                        (checkout / name).symlink_to("from-main.md")
                    return {"result": "blocked", "summary": reason}

                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=blocked):
                    self.assertTrue(controller.review_pr(pull))
                controller.comment_once.assert_called_once()
                body = controller.comment_once.call_args.args[2]
                self.assertIn(expected, body)
                for unsafe in ("@team", "https://", "someone/private", "`now`"):
                    self.assertNotIn(unsafe, body)
                self.assertEqual(self.remote_head(root), head)

    def test_resolution_preserves_setext_headings_but_no_extra_separator(self) -> None:
        prefix = "A long heading\n==============\n\nHeading\n=======\n\n"
        for width, extra in ((7, ""), (7, "=======\n"), (10, "=======\n"), (10, "==========\n")):
            with self.subTest(width=width, extra=extra):
                controller, root = self.make_controller()
                head, env = self.conflicted_repository(root, prefix=prefix, width=width)
                pull = self.dirty_pull(controller, head)

                def resolve(checkout, *_args, **_kwargs):
                    (checkout / "README.md").write_text(prefix + "resolved\n" + extra)
                    return {"result": "changed"}

                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=resolve):
                    self.assertTrue(controller.review_pr(pull))
                content = subprocess.check_output(["git", "show", "agent/issue-5:README.md"], cwd=root / "origin.git", text=True)
                self.assertEqual(content, prefix + ("branch\n" if extra else "resolved\n"))

    def test_modify_delete_alongside_text_conflict_stops_before_worker(self) -> None:
        controller, root = self.make_controller()
        head, env = self.conflicted_repository(root, mixed=True)
        pull = self.dirty_pull(controller, head)
        with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise") as worker:
            self.assertTrue(controller.review_pr(pull))
        worker.assert_not_called()
        controller.labels.assert_called_once_with(5, "human-review-required", "agent:blocked")
        self.assertEqual(self.remote_head(root), head)

    def test_merge_separator_cannot_replace_a_heading_underline(self) -> None:
        for prefix in ("Heading\n=======\n\n", "branch\n=======\nmain\n\n"):
            with self.subTest(prefix=prefix):
                controller, root = self.make_controller()
                head, env = self.conflicted_repository(root, prefix=prefix)
                pull = self.dirty_pull(controller, head)

                def partial(checkout, *_args, **_kwargs):
                    (checkout / "README.md").write_text(prefix.replace("=======\n", "") + "branch\n=======\nmain\n")
                    return {"result": "changed"}

                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=partial):
                    self.assertTrue(controller.review_pr(pull))
                self.assertEqual(self.remote_head(root), head)
                self.assertIn("pr_conflict_unresolved", controller.log_path.read_text())

    def test_owner_conflicts_in_protected_files_stop_before_worker(self) -> None:
        for name in (".github/workflows/ci.yml", "maintainer/controller.py"):
            with self.subTest(name=name):
                controller, root = self.make_controller()
                controller.config["full_auto"] = True
                head, env = self.conflicted_repository(root, name)
                pull = self.dirty_pull(controller, head, name)
                pull["labels"].clear()
                pull["author"] = controller.gh_json.return_value["author"] = {"login": "bot"}
                self.assertTrue(controller.owns_pull(pull))
                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise") as worker:
                    self.assertTrue(controller.review_pr(pull))
                worker.assert_not_called()
                controller.labels.assert_called_once_with(5, "human-review-required", "agent:blocked")
                controller.comment_once.assert_called_once()
                self.assertEqual(self.remote_head(root), head)

    def test_partial_markers_are_never_pushed(self) -> None:
        for width, marker in ((7, "="), (5, "|"), (10, "<"), (10, ">")):
            with self.subTest(width=width, marker=marker):
                controller, root = self.make_controller()
                head, env = self.conflicted_repository(root, width=width)
                env.update(GIT_CONFIG_COUNT="2", GIT_CONFIG_KEY_1="merge.conflictStyle", GIT_CONFIG_VALUE_1="diff3")
                pull = self.dirty_pull(controller, head)

                def partial(checkout, *_args, **_kwargs):
                    path = checkout / "README.md"
                    lines = path.read_text().splitlines(keepends=True)
                    self.assertTrue(any(line.startswith(marker * width) for line in lines))
                    path.write_text("".join(line for line in lines if line[0] not in set("<=>|") - {marker}))
                    return {"result": "changed"}

                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=partial) as worker:
                    self.assertTrue(controller.review_pr(pull))
                worker.assert_called_once()
                self.assertEqual(self.remote_head(root), head)

    def test_literal_conflict_filenames(self) -> None:
        for name in ("docs/café.md", ":(glob)odd[1]\t\nfile.md"):
            with self.subTest(name=name):
                controller, root = self.make_controller()
                head, env = self.conflicted_repository(root, name)
                pull = self.dirty_pull(controller, head, name)

                def resolve(checkout, *_args, **_kwargs):
                    (checkout / name).write_text("resolved\n")
                    return {"result": "changed"}

                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=resolve):
                    self.assertTrue(controller.review_pr(pull))
                content = subprocess.check_output(["git", "show", f"agent/issue-5:{name}"], cwd=root / "origin.git")
                self.assertEqual(content, b"resolved\n")

    def test_conflict_worker_cannot_include_unrelated_edits_even_when_trusted(self) -> None:
        for extra in ("from-main.md", "AGENTS.md"):
            with self.subTest(extra=extra):
                controller, root = self.make_controller()
                head, env = self.conflicted_repository(root)
                pull = self.dirty_pull(controller, head)
                controller.owns_pull = mock.Mock(return_value=True)

                def stray(checkout, *_args, **_kwargs):
                    (checkout / "README.md").write_text("resolved\n")
                    (checkout / extra).write_text("unrelated\n")
                    return {"result": "changed"}

                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=stray):
                    self.assertTrue(controller.review_pr(pull))
                controller.labels.assert_called_once_with(5, "human-review-required", "agent:blocked")
                self.assertEqual(self.remote_head(root), head)

    def test_replaced_parent_never_opens_external_file(self) -> None:
        controller, root = self.make_controller()
        name = "docs/page.md"
        head, env = self.conflicted_repository(root, name)
        pull = self.dirty_pull(controller, head, name)
        fixture = root / "page.md"
        fixture.write_text("outside the checkout\n")
        original_open = Path.open

        def guarded_open(path, *args, **kwargs):
            self.assertNotEqual(path.resolve(), fixture)
            return original_open(path, *args, **kwargs)

        def replace_parent(checkout, *_args, **_kwargs):
            (checkout / name).unlink()
            (checkout / "docs").rmdir()
            (checkout / "docs").symlink_to(root, target_is_directory=True)
            return {"result": "changed"}

        with mock.patch.dict("os.environ", env), mock.patch.object(Path, "open", guarded_open), \
                mock.patch("maintainer.controller.agent.revise", side_effect=replace_parent):
            self.assertTrue(controller.review_pr(pull))
        controller.labels.assert_called_once_with(5, "human-review-required", "agent:blocked")
        self.assertEqual(self.remote_head(root), head)

    def test_conflict_revision_attempts_survive_restarts_and_merge_failures(self) -> None:
        for failed_merge in (True, False):
            with self.subTest(failed_merge=failed_merge):
                controller, root = self.make_controller()
                head, env = self.conflicted_repository(root)
                controller.state["repairs"] = {"5": 4}
                controller.save()
                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise",
                                                                  return_value={"result": "changed"}) as worker:
                    for attempt in range(4):
                        controller = Controller(controller.config)
                        pull = self.dirty_pull(controller, head)
                        if failed_merge:
                            controller.merge_main = mock.Mock(side_effect=ControllerError("merge failed"))
                        self.assertTrue(controller.review_pr(pull))
                        if attempt < 3:
                            controller.labels.assert_not_called()
                        elif failed_merge:
                            controller.merge_main.assert_not_called()
                controller.labels.assert_called_once_with(5, "human-review-required", "agent:failed")
                saved = json.loads(controller.state_path.read_text())
                self.assertEqual(saved["attempts"][f"pr:5:{head}"], 3)
                self.assertEqual(saved["repairs"], {"5": 4})
                self.assertEqual(worker.call_count, 0 if failed_merge else 3)
                self.assertEqual(saved["conflict_repairs"].get("5", 0), worker.call_count)
                self.assertEqual(self.remote_head(root), head)

    def test_conflict_repair_cap_spans_heads_and_leaves_review_repairs_available(self) -> None:
        controller, root = self.make_controller()
        head, env = self.conflicted_repository(root)
        work = root / "work"
        subprocess.run(["git", "checkout", "-q", "agent/issue-5"], cwd=work, check=True)
        with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise",
                                                          return_value={"result": "changed"}) as worker:
            for attempt in range(4):
                controller = Controller(controller.config)
                pull = self.dirty_pull(controller, head)
                self.assertTrue(controller.review_pr(pull))
                self.assertEqual(worker.call_count, attempt + 1)
                self.assertEqual(controller.state["attempts"][f"pr:5:{head}"], 1)
                subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@example.invalid",
                                "commit", "-qm", f"revision {attempt}", "--allow-empty"], cwd=work, check=True)
                subprocess.run(["git", "push", "-q", "origin", "agent/issue-5"], cwd=work, check=True)
                head = self.remote_head(root)
            controller = Controller(controller.config)
            pull = self.dirty_pull(controller, head)
            self.assertTrue(controller.review_pr(pull))
            controller.labels.assert_called_once_with(5, "agent:failed")
            controller.run.assert_not_called()
            self.assertEqual(worker.call_count, 4)
            self.assertEqual(controller.state.get("repairs", {}), {})
            controller.state["pending_repairs"] = {"5": {"sha": head, "reviews": [{"summary": "ordinary review"}]}}
            pull["labels"].append({"name": "agent:failed"})
            self.assertFalse(controller.review_pr(pull))
            self.assertEqual(worker.call_count, 4)
            pull["labels"].remove({"name": "agent:failed"})
            self.assertTrue(controller.review_pr(pull))
            self.assertEqual(worker.call_count, 5)
            self.assertEqual(controller.state["repairs"], {"5": 1})
            self.assertEqual(controller.state["conflict_repairs"], {"5": 4})

    def test_conflict_respects_lower_revision_cap_after_prior_review(self) -> None:
        controller, _ = self.make_controller()
        controller.config["max_attempts_per_item"] = 1
        head = "a" * 40
        controller.state["attempts"][f"pr:5:{head}"] = 1
        pull = self.dirty_pull(controller, head)
        controller.run = mock.Mock(side_effect=AssertionError("must stop before checkout"))
        self.assertTrue(controller.review_pr(pull))
        controller.labels.assert_called_once_with(5, "human-review-required", "agent:failed")
        self.assertEqual(controller.state["agent_jobs"], 0)

    def pull_response(self, pulls: list[dict], cursor: str | None = None) -> str:
        nodes = [{**pull, "labels": {"nodes": pull.get("labels", []), "pageInfo": {"hasNextPage": False}}}
                 for pull in pulls]
        return json.dumps({"data": {"repository": {"pullRequests": {
            "nodes": nodes, "pageInfo": {"hasNextPage": bool(cursor), "endCursor": cursor},
        }}}})

    def test_oldest_pull_is_selected_before_the_page_limit(self) -> None:
        controller, _ = self.make_controller()
        controller.auth_preflight = mock.Mock()
        controller.review_pr = mock.Mock(return_value=True)

        def page(args):
            numbers = list(range(31, 0, -1))
            query = next(arg for arg in args if arg.startswith("query="))
            self.assertIn("states: OPEN", query)
            self.assertIn("first: 30", query)
            if "orderBy: {field: CREATED_AT, direction: ASC}" in query:
                numbers.reverse()
            return self.pull_response([{"number": n} for n in numbers[:30]], "next")

        controller.run = mock.Mock(side_effect=page)
        controller.state["script_requests"] = {"31": {"tries": 3}}
        controller.once()
        controller.run.assert_called_once()
        self.assertEqual(controller.state["script_requests"]["31"]["tries"], 3)
        self.assertEqual([call.args[0]["number"] for call in controller.review_pr.call_args_list], [1, 2])

    def test_thirty_skipped_pulls_do_not_hide_the_next_page(self) -> None:
        controller, _ = self.make_controller()
        controller.auth_preflight = mock.Mock()
        controller.config["max_items_per_run"] = 1
        older = [{"number": n, "headRefOid": "b" * 40, "isDraft": n % 2 == 0,
                  "labels": [{"name": "agent:blocked"}] if n % 2 else []} for n in range(1, 31)]
        controller.run = mock.Mock(side_effect=[self.pull_response(older, "cursor30"),
                                                self.pull_response([{"number": 31, "headRefOid": "c" * 40}])])
        controller.changed_files = mock.Mock(return_value=[{"filename": "AGENTS.md"}])
        controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
        controller.labels = mock.Mock()
        controller.comment_once = mock.Mock()
        controller.once()
        self.assertIn("after=cursor30", controller.run.call_args.args[0])
        controller.changed_files.assert_called_once_with(31)
        controller.labels.assert_called_once_with(31, "human-review-required")

    @mock.patch("maintainer.controller.script_reader.handle")
    def test_script_requests_are_read_even_when_a_review_fails(self, handle: mock.Mock) -> None:
        controller, _ = self.make_controller()
        controller.auth_preflight = mock.Mock()
        controller.review_pr = mock.Mock(side_effect=agent.UsageLimit("usage limit"))
        request = {"number": 1, "headRefName": "review/game", "createdAt": "1"}
        controller.pull_page = mock.Mock(return_value=([request, {"number": 2, "headRefName": "x", "createdAt": "2"}], None))
        with mock.patch("maintainer.controller.script_reader.is_request", side_effect=lambda pull: pull is request), \
                self.assertRaises(agent.UsageLimit):
            controller.once()
        handle.assert_called_once_with(controller, [request], complete=False)

    def test_zero_budget_preserves_request_attempts_and_never_scouts(self) -> None:
        controller, _ = self.make_controller()
        controller.config.update(max_items_per_run=0, full_auto=True, scout=True)
        controller.state.update(script_requests={"5": {"tries": 3}}, pull_cursor="next")
        controller.save()
        controller.auth_preflight = mock.Mock()
        controller.run = mock.Mock(side_effect=AssertionError("no queue queries"))
        controller.scout = mock.Mock()
        controller.once()
        controller.scout.assert_not_called()
        saved = Controller(controller.config).state
        self.assertEqual(saved["script_requests"], {"5": {"tries": 3}})
        self.assertEqual(saved["pull_cursor"], "next")

    def test_waiting_pulls_have_a_bounded_scan_that_resumes_after_restart(self) -> None:
        controller, _ = self.make_controller()
        controller.config.update(full_auto=True, scout=True)
        controller.state["script_requests"] = {"5": {"tries": 3}}
        pages = [self.pull_response([{"number": n} for n in range(start, start + 30)], f"after{start + 29}")
                 for start in (1, 31)]
        for responses, first, last in ((pages, 1, 60), ([self.pull_response([{"number": 61}])], 61, 61)):
            controller.auth_preflight = mock.Mock()
            controller.run = mock.Mock(side_effect=responses)
            controller.gh_json = mock.Mock(return_value=[])
            controller.review_pr = mock.Mock(return_value=False)
            controller.scout = mock.Mock()
            controller.once()
            self.assertEqual(controller.run.call_count, len(responses))
            self.assertEqual([call.args[0]["number"] for call in controller.review_pr.call_args_list],
                             list(range(first, last + 1)))
            if first == 61:
                self.assertIn("after=after60", controller.run.call_args.args[0])
            controller.scout.assert_not_called()
            controller = Controller(controller.config)
            self.assertEqual(controller.state["script_requests"], {"5": {"tries": 3}})
        self.assertIsNone(controller.state.get("pull_cursor"))

    def test_pull_pages_keep_apps_separate_from_the_owner_and_require_progress(self) -> None:
        controller, _ = self.make_controller()
        controller.config["full_auto"] = True
        pull = {"number": 4, "author": {"__typename": "Bot", "login": "bot"}, "isCrossRepository": False}
        controller.run = mock.Mock(return_value=self.pull_response([pull], "same"))
        pulls, cursor = controller.pull_page(None)
        self.assertFalse(controller.owns_pull(pulls[0]))
        with self.assertRaisesRegex(ControllerError, "cursor"):
            controller.pull_page(cursor)

    def test_trusted_escalations_survive_restart_without_charging_the_queue_again(self) -> None:
        controller, _ = self.make_controller()
        controller.config["full_auto"] = True
        pulls = [{"number": n, "headRefOid": str(n) * 40, "isCrossRepository": False,
                  "author": {"login": "bot"}, "headRefName": f"fix/{n}", "labels": []} for n in (1, 2, 3)]
        for numbers in ([1, 2], [3]):
            controller = Controller(controller.config)
            controller.auth_preflight = mock.Mock()
            controller.pull_page = mock.Mock(return_value=(pulls, None))
            controller.gh_json = mock.Mock(return_value=[])
            controller.changed_files = mock.Mock(return_value=[{"filename": "app/x.go", "patch": None}])
            controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
            controller.labels = mock.Mock()
            controller.remove_labels = mock.Mock()
            controller.comment_once = mock.Mock()
            controller.once()
            self.assertEqual(controller.changed_files.call_args_list, [mock.call(n) for n in numbers])
            self.assertEqual(controller.labels.call_args_list, [mock.call(n, "human-review-required") for n in numbers])
            controller.remove_labels.assert_not_called()
            for n in numbers:
                pulls[n - 1]["labels"] = [{"name": "human-review-required"}]
        self.assertTrue(controller.review_pr({**pulls[0], "headRefOid": "4" * 40}))
        controller.changed_files.assert_called_with(1)
        self.assertTrue(controller.review_pr({**pulls[1], "labels": []}))
        controller.changed_files.assert_called_with(2)

    def test_oldest_pull_goes_first(self) -> None:
        controller, _ = self.make_controller()
        controller.auth_preflight = mock.Mock()
        controller.run = mock.Mock(return_value=self.pull_response([{"number": 9}, {"number": 4}]))
        controller.gh_json = mock.Mock(return_value=[])
        controller.review_pr = mock.Mock(return_value=False)
        controller.once()
        self.assertEqual([call.args[0]["number"] for call in controller.review_pr.call_args_list], [4, 9])


if __name__ == "__main__":
    unittest.main()
