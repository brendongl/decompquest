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

    def test_codex_never_reads_beyond_its_package(self) -> None:
        self.assertEqual(agent._cli_package(Path("/usr/bin/codex")), "/usr/bin/codex")
        self.assertEqual(agent._cli_package(Path("/x/node_modules/@openai/codex/bin/codex.js")),
                         "/x/node_modules/@openai")

    def test_codex_reviewers_are_told_to_read_the_checkout(self) -> None:
        with mock.patch.dict(agent.ENGINE, {"name": "codex"}):
            self.assertIn("read-only shell commands", agent._tools())
        with mock.patch.dict(agent.ENGINE, {"name": "claude"}):
            self.assertIn("no command", agent._tools())


if __name__ == "__main__":
    unittest.main()
