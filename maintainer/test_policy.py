from __future__ import annotations

import unittest

from maintainer.policy import classify


class PolicyTests(unittest.TestCase):
    def test_normal_source_is_low_risk(self) -> None:
        self.assertTrue(classify(["README.md", "BUGS.md", "mockups/dash.html"]).autonomous)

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


if __name__ == "__main__":
    unittest.main()
