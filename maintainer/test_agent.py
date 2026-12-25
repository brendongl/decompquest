from __future__ import annotations

import json
import os
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest import mock

from maintainer import agent


class AgentTests(unittest.TestCase):
    @mock.patch("maintainer.agent._run_cli", agent._communicate)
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

    @mock.patch("maintainer.agent._run_cli", agent._communicate)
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

    def test_timeout_reaps_detached_helper_after_launcher_exits(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            checkout = Path(directory)
            # The launcher exits, leaving the new session holding both output pipes.
            codex = checkout / "codex"
            codex.write_text(f"#!{sys.executable} -I\n" + """
import pathlib, subprocess, sys
assert sys.argv[-1] == "-"
pathlib.Path("prompt").write_text(sys.stdin.read())
helper = subprocess.Popen([sys.executable, "-I", "-c", "import time; time.sleep(10)"],
                          start_new_session=True)
pathlib.Path("pid").write_text(str(helper.pid))
""")
            codex.chmod(0o700)
            started = time.monotonic()
            with mock.patch.dict(agent.ENGINE, name="codex"), mock.patch.dict(os.environ, SPARE_CYCLES_CODEX=str(codex)):
                with self.assertRaisesRegex(agent.AgentError, "timed out"):
                    agent.run_agent(checkout, "review\nthese files", agent.REVIEW_SCHEMA, editing=False, timeout=1)
            self.assertLess(time.monotonic() - started, 5)
            self.assertEqual((checkout / "prompt").read_text(), "review\nthese files")
            pid = int((checkout / "pid").read_text())
            with self.assertRaises(ProcessLookupError):
                os.kill(pid, 0)

    def test_stopped_supervisor_cannot_leave_cli_or_detached_helper(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            checkout = Path(directory)
            script = """
import os, pathlib, signal, subprocess, sys, time
helper = subprocess.Popen([sys.executable, "-I", "-c", "import time; time.sleep(20)"],
                          start_new_session=True)
pathlib.Path("pids").write_text(f"{os.getppid()} {os.getpid()} {helper.pid}")
os.kill(os.getppid(), signal.SIGSTOP)
time.sleep(20)
"""
            started = time.monotonic()
            with self.assertRaisesRegex(agent.AgentError, "supervisor timed out"):
                agent._run_cli([sys.executable, "-I", "-c", script], checkout, 1)
            self.assertLess(time.monotonic() - started, 10)
            for pid in (checkout / "pids").read_text().split():
                with self.subTest(pid=pid), self.assertRaises(ProcessLookupError):
                    os.kill(int(pid), 0)

    def test_supervised_claude_gets_eof_and_filtered_environment(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            checkout = Path(directory)
            claude = checkout / "claude"
            claude.write_text(f"#!{sys.executable} -I\n" + """
import os, sys
assert sys.argv[-1] == "review" and sys.stdin.read() == ""
assert "TEST_TOKEN" not in os.environ
print('{"structured_output":{"verdict":"approve"}}')
""")
            claude.chmod(0o700)
            with mock.patch.dict(os.environ, SPARE_CYCLES_CLAUDE=str(claude), TEST_TOKEN="filtered"):
                result = agent.run_agent(checkout, "review", agent.REVIEW_SCHEMA, editing=False, timeout=2)
            self.assertEqual(result, {"verdict": "approve"})

    def test_codex_never_reads_beyond_its_package(self) -> None:
        self.assertEqual(agent._cli_package(Path("/usr/bin/codex")), "/usr/bin/codex")
        self.assertEqual(agent._cli_package(Path("/x/node_modules/@openai/codex/bin/codex.js")),
                         "/x/node_modules/@openai")


if __name__ == "__main__":
    unittest.main()
