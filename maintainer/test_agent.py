from __future__ import annotations

import json
import signal
import subprocess
import unittest
from pathlib import Path
from unittest import mock

from maintainer import agent


class AgentTests(unittest.TestCase):
    @mock.patch("maintainer.agent.subprocess.Popen")
    def test_installed_claude_path_is_used(self, popen: mock.Mock) -> None:
        process = popen.return_value.__enter__.return_value
        process.returncode = 0
        process.communicate.return_value = (
            json.dumps({"structured_output": {"verdict": "approve", "summary": "ok", "findings": []}}), "",
        )
        with mock.patch.dict("os.environ", {"SPARE_CYCLES_CLAUDE": "/opt/verified/claude"}, clear=False):
            result = agent.run_agent(Path("."), "review", agent.REVIEW_SCHEMA, editing=False)
        self.assertEqual(result["verdict"], "approve")
        self.assertEqual(popen.call_args.args[0][0], "/opt/verified/claude")
        self.assertEqual(popen.call_args.args[0][-1], "review")
        self.assertEqual(popen.call_args.kwargs["stdin"], subprocess.DEVNULL)
        self.assertTrue(popen.call_args.kwargs["start_new_session"])
        process.communicate.assert_called_once_with(input=None, timeout=1200)

    @mock.patch("maintainer.agent.os.killpg")
    @mock.patch("maintainer.agent.subprocess.Popen")
    def test_codex_supplies_prompt_and_kills_group_on_caller_timeout(self, popen, killpg) -> None:
        process = popen.return_value.__enter__.return_value
        process.pid = 123
        process.communicate.side_effect = subprocess.TimeoutExpired("codex", 7)
        with mock.patch.dict(agent.ENGINE, name="codex"), mock.patch.dict("os.environ", SPARE_CYCLES_CODEX="codex"):
            with self.assertRaisesRegex(agent.AgentError, "timed out"):
                agent.run_agent(Path("."), "review", agent.REVIEW_SCHEMA, editing=False, timeout=7)
        self.assertEqual(popen.call_args.args[0][-1], "-")
        self.assertEqual(popen.call_args.kwargs["stdin"], subprocess.PIPE)
        self.assertTrue(popen.call_args.kwargs["start_new_session"])
        process.communicate.assert_called_once_with(input="review", timeout=7)
        killpg.assert_called_once_with(123, signal.SIGKILL)
        popen.return_value.__exit__.assert_called_once()

    def test_codex_never_reads_beyond_its_package(self) -> None:
        self.assertEqual(agent._cli_package(Path("/usr/bin/codex")), "/usr/bin/codex")
        self.assertEqual(agent._cli_package(Path("/x/node_modules/@openai/codex/bin/codex.js")),
                         "/x/node_modules/@openai")


if __name__ == "__main__":
    unittest.main()
