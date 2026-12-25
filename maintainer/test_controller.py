from __future__ import annotations

import json
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from maintainer.controller import AuthError, Controller, ControllerError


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

    def conflicted_repository(self, root: Path, name: str = "README.md", *, mixed: bool = False,
                              main_change: str = "conflict", width: int = 7) -> tuple[str, dict[str, str]]:
        """A local stand-in for GitHub with a configurable main branch and an agent/issue-5 head."""
        origin, work = root / "origin.git", root / "work"
        def git(*arguments: str, cwd: Path = work) -> str:
            return subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", *arguments],
                                  cwd=cwd, check=True, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE).stdout.strip()
        git("init", "-q", "--bare", "-b", "main", str(origin), cwd=root)
        git("clone", "-q", str(origin), str(work), cwd=root)
        git("checkout", "-q", "-b", "main")
        target = work / name
        target.parent.mkdir(exist_ok=True)
        target.write_text("start\n")
        if width != 7:
            (work / ".gitattributes").write_text(f"*.md conflict-marker-size={width}\n")
        if mixed:
            (work / "deleted.md").write_text("original\n")
        git("add", "."), git("commit", "-qm", "start"), git("push", "-q", "origin", "main")
        git("checkout", "-q", "-b", "agent/issue-5")
        target.write_text("branch\n")
        if mixed:
            (work / "deleted.md").write_text("edited\n")
        git("commit", "-qam", "branch"), git("push", "-q", "origin", "agent/issue-5")
        head = git("rev-parse", "HEAD")
        git("checkout", "-q", "main")
        if main_change != "none":
            if main_change == "conflict":
                target.write_text("main\n")
            if mixed:
                (work / "deleted.md").unlink()
            (work / "from-main.md").write_text("keep this change\n")
            git("add", "."), git("commit", "-qam", "main"), git("push", "-q", "origin", "main")
        return head, {"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": f"url.{origin}.insteadOf",
                      "GIT_CONFIG_VALUE_0": "https://github.com/example/spare-cycles.git"}

    def dirty_pull(self, controller: Controller, head: str, name: str = "README.md") -> dict:
        controller.changed_files = mock.Mock(return_value=[{"filename": name, "changes": 1}])
        controller.add_tree_modes = mock.Mock(side_effect=lambda _sha, files: files)
        controller.gh_json = mock.Mock(return_value={"mergeStateStatus": "DIRTY", "baseRefName": "main"})
        controller.required_check_passed = mock.Mock(side_effect=AssertionError("no checks run on a conflict"))
        controller.auth_preflight = mock.Mock()
        controller.remove_labels = mock.Mock()
        controller.labels = mock.Mock()
        controller.comment_once = mock.Mock()
        return {"number": 5, "headRefOid": head, "headRefName": "agent/issue-5", "isDraft": False,
                "isCrossRepository": False, "labels": [{"name": "agent:auto-merge"}]}

    def remote_head(self, root: Path) -> str:
        return subprocess.check_output(["git", "rev-parse", "agent/issue-5"], cwd=root / "origin.git", text=True).strip()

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
                pull = self.dirty_pull(controller, head)
                with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise", side_effect=worker):
                    self.assertTrue(controller.review_pr(pull))
                controller.labels.assert_not_called()
                controller.comment_once.assert_not_called()
                def show(what: str) -> str:
                    return subprocess.run(["git", "show", what], cwd=Path(directory) / "origin.git", check=True, text=True,
                                          stdout=subprocess.PIPE).stdout
                self.assertEqual(show("agent/issue-5:README.md"), "main and branch\n" if resolved else "branch\n")
                if resolved:  # a real merge, so GitHub no longer sees a conflict
                    self.assertEqual(show("agent/issue-5^2:README.md"), "main\n")
                    self.assertEqual(show("agent/issue-5:from-main.md"), "keep this change\n")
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

    def test_modify_delete_alongside_text_conflict_stops_before_worker(self) -> None:
        controller, root = self.make_controller()
        head, env = self.conflicted_repository(root, mixed=True)
        pull = self.dirty_pull(controller, head)
        with mock.patch.dict("os.environ", env), mock.patch("maintainer.controller.agent.revise") as worker:
            self.assertTrue(controller.review_pr(pull))
        worker.assert_not_called()
        controller.labels.assert_called_once_with(5, "human-review-required", "agent:blocked")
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

    def test_oldest_pull_is_selected_before_the_page_limit(self) -> None:
        controller, _ = self.make_controller()
        controller.auth_preflight = mock.Mock()
        controller.review_pr = mock.Mock(return_value=True)

        def page(args):
            numbers = list(range(31, 0, -1))
            if "--search" in args and args[args.index("--search") + 1] == "sort:created-asc":
                numbers.reverse()
            return [{"number": n} for n in numbers[:int(args[args.index("--limit") + 1])]]

        controller.gh_json = mock.Mock(side_effect=page)
        controller.once()
        self.assertEqual([call.args[0]["number"] for call in controller.review_pr.call_args_list], [1, 2])

    def test_oldest_pull_goes_first(self) -> None:
        controller, _ = self.make_controller()
        controller.auth_preflight = mock.Mock()
        controller.gh_json = mock.Mock(side_effect=[[{"number": 9}, {"number": 4}], []])
        controller.review_pr = mock.Mock(return_value=False)
        controller.once()
        self.assertEqual([call.args[0]["number"] for call in controller.review_pr.call_args_list], [4, 9])


if __name__ == "__main__":
    unittest.main()
