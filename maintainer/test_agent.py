from __future__ import annotations

import json
import unittest
from pathlib import Path
from unittest import mock

from maintainer import agent


class AgentTests(unittest.TestCase):
    @mock.patch("maintainer.agent.subprocess.run")
    def test_installed_claude_path_is_used(self, run: mock.Mock) -> None:
        run.return_value = mock.Mock(
            returncode=0,
            stdout=json.dumps({"structured_output": {"verdict": "approve", "summary": "ok", "findings": []}}),
            stderr="",
        )
        with mock.patch.dict("os.environ", {"SPARE_CYCLES_CLAUDE": "/opt/verified/claude"}, clear=False):
            result = agent.run_agent(Path("."), "review", agent.REVIEW_SCHEMA, editing=False)
        self.assertEqual(result["verdict"], "approve")
        self.assertEqual(run.call_args.args[0][0], "/opt/verified/claude")


if __name__ == "__main__":
    unittest.main()
