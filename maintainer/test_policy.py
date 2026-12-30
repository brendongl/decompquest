from __future__ import annotations

import unittest

from maintainer.policy import classify
from tools.ci.policy import classify as ci_classify


class PolicyTests(unittest.TestCase):
    def test_project_package_installer_requires_human_review(self) -> None:
        paths = ["app/pypackages.go"]
        self.assertFalse(classify(paths).autonomous)
        self.assertEqual(ci_classify(paths)["risk"], "human-review-required")

    def test_normal_source_is_low_risk(self) -> None:
        decision = classify(["README.md", "BUGS.md", "mockups/dash.html"])
        self.assertTrue(decision.autonomous)
        self.assertEqual(decision.risk, "documentation")
        self.assertEqual(decision.review_count, 2)

    def test_routine_product_code_gets_three_reviews(self) -> None:
        decision = classify(["app/models.go", "webui/static/app.js", "webui/static/map.js"])
        self.assertTrue(decision.autonomous)
        self.assertEqual(decision.risk, "routine-code")
        self.assertEqual(decision.review_count, 3)

    def test_protected_paths_require_human(self) -> None:
        decision = classify([".github/workflows/ci.yml", "app/remote.go", "maintainer/controller.py"])
        self.assertFalse(decision.autonomous)
        self.assertEqual(decision.risk, "human-review-required")
        self.assertEqual(len(decision.reasons), 3)

    def test_binary_large_rename_and_bad_path_require_human(self) -> None:
        decision = classify([
            {"filename": "assets/tool.zip", "changes": 1, "status": "added"},
            {"filename": "webui/static/app.js", "changes": 6000, "status": "renamed"},
            {"filename": "../outside", "changes": 1, "status": "added"},
            {"filename": "docs/link", "changes": 1, "status": "symlink"},
        ])
        self.assertFalse(decision.autonomous)
        self.assertGreaterEqual(len(decision.reasons), 5)

    def test_test_removal_or_net_deletion_requires_human(self) -> None:
        decision = classify([
            {"filename": "app/project_test.go", "status": "modified", "additions": 1, "deletions": 8},
            {"filename": "scanner/main_test.go", "status": "removed", "additions": 0, "deletions": 50},
        ])
        self.assertFalse(decision.autonomous)
        self.assertTrue(any("test weakening" in reason for reason in decision.reasons))

    def test_new_network_or_credential_capability_requires_human(self) -> None:
        decision = classify([
            {"filename": "webui/static/app.js", "status": "modified", "patch": "+fetch('https://example.invalid')"},
            {"filename": "app/models.go", "status": "modified", "patch": "+const apiKey = input"},
        ])
        self.assertFalse(decision.autonomous)
        self.assertEqual(sum("new sensitive capability" in reason for reason in decision.reasons), 2)

    def test_owner_work_is_reviewed_instead_of_waiting_for_a_person(self) -> None:
        decision = classify(["internal/ghpr/ghpr.go", "app/providers.go", ".github/workflows/ci.yml"], trusted=True)
        self.assertTrue(decision.autonomous)
        self.assertEqual(decision.review_count, 3)

    def test_owner_work_still_stops_for_what_cannot_be_reviewed(self) -> None:
        decision = classify([{"filename": "assets/tool.zip", "changes": 1, "status": "added"}], trusted=True)
        self.assertFalse(decision.autonomous)


if __name__ == "__main__":
    unittest.main()
