import json
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from maintainer import agent, controller, install


class StartupTests(unittest.TestCase):
    def setUp(self):
        self.home = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        self.enterContext(mock.patch.object(Path, "home", return_value=self.home))
        self.enterContext(mock.patch.dict(agent.ENGINE))
        self.enterContext(mock.patch.dict("os.environ", {"PATH": "/usr/bin", "GH_TOKEN": "private"}, clear=True))
        self.enterContext(mock.patch.object(agent, "_go_env", side_effect={
            "GOROOT": "/usr/local/go", "GOMODCACHE": "/modules",
        }.get))
        self.config = self.home / ".config/spare-cycles-maintainer/config.json"
        self.unit = self.home / ".config/systemd/user/spare-cycles-maintainer.service"
        self.state = self.home / ".local/state/spare-cycles-maintainer/state.json"

    def install_engine(self, engine):
        argv = ["install", "--repo", "example/project", "--github-login", "bot", "--no-start"]
        with mock.patch("sys.argv", argv), mock.patch.object(install.subprocess, "run"), \
                mock.patch.object(install.shutil, "which", side_effect={engine: "/opt/" + engine}.get):
            install.main()
        self.assertEqual(json.loads(self.config.read_text()).get("engine", "claude"), engine)
        lines = self.unit.read_text().splitlines()
        for setting in ("NoNewPrivileges=yes", "LockPersonality=yes", "PrivateTmp=yes", "ProtectSystem=strict",
                        "ProtectHome=read-only", "RuntimeDirectoryMode=0700", "RuntimeDirectory=spare-cycles-maintainer",
                        "Environment=TMPDIR=%t/spare-cycles-maintainer", "Environment=SPARE_CYCLES_CODEX_SERVICE=1"):
            self.assertIn(setting, lines)
        self.assertEqual([line for line in lines if line.startswith("ReadWritePaths=")],
                         [f"ReadWritePaths={self.state.parent} -{self.home}/.claude -{self.home}/.codex"])
        for line in lines:
            if line.startswith("Environment=SPARE_CYCLES_"):
                key, value = line.removeprefix("Environment=").split("=", 1)
                self.enterContext(mock.patch.dict("os.environ", {key: value}))
        self.enterContext(mock.patch("sys.argv", ["controller", "--config", str(self.config)]))

    def test_codex_failures_never_enter_queue_or_change_state(self):
        self.install_engine("codex")
        original = json.dumps({"attempts": {"issue:3": 2}, "repairs": {"7": 1}, "agent_jobs": 3})
        self.state.write_text(original)
        ok = subprocess.CompletedProcess([], 0, stdout="read")
        failed = subprocess.CompletedProcess([], 1, stderr="sandbox unavailable")
        for results in ([failed], [FileNotFoundError("codex")], [subprocess.TimeoutExpired("codex", 120)],
                        [ok, failed], [ok, subprocess.TimeoutExpired("codex", 120)], [ok, ok]):
            with self.subTest(results=results), mock.patch.object(agent.subprocess, "run", side_effect=results) as run, \
                    mock.patch.object(controller.Controller, "once") as once, \
                    mock.patch.object(controller.Controller, "labels") as labels, \
                    mock.patch.object(controller.Controller, "remove_labels") as remove:
                self.assertEqual(controller.main(), 1)
                self.assertEqual(run.call_count, len(results))
                once.assert_not_called()
                labels.assert_not_called()
                remove.assert_not_called()
                self.assertEqual(self.state.read_text(), original)

    def test_installed_codex_probes_use_worker_permissions_before_queue(self):
        self.install_engine("codex")
        checkouts = []
        profiles = []

        def probe(command, *, cwd, env, timeout, **kwargs):
            editing = bool(checkouts)
            checkouts.append(cwd)
            self.assertEqual(timeout, 120)
            self.assertNotIn("GH_TOKEN", env)
            self.assertEqual((cwd / "probe").read_text(), "read")
            self.assertEqual(command[0], "/usr/bin/systemd-run")
            for flag in ("--user", "--pipe", "--property=NoNewPrivileges=yes", "--property=LockPersonality=yes",
                         "/usr/bin/bwrap", "--clearenv", "--unshare-pid", "--unshare-user"):
                self.assertIn(flag, command)
            self.assertNotIn(str(self.state.parent), command)
            self.assertNotIn(str(self.home), [command[i+1] for i, arg in enumerate(command) if arg == "--bind"])
            self.assertEqual(command[command.index(str(cwd))-1], "--bind" if editing else "--ro-bind")
            self.assertIn("/opt/codex", command)
            self.assertIn("sandbox", command)
            self.assertIn("/usr/bin/tee" if editing else "/usr/bin/cat", command)
            self.assertIn('default_permissions="sc"', command)
            rules = next(arg for arg in command if arg.startswith("permissions.sc.filesystem="))
            profiles.append(rules.replace(command[-1].removesuffix("/probe"), "CACHE") if editing else rules)
            self.assertIn('":minimal"="read"', rules)
            self.assertIn('":workspace_roots"={"."="write"}' if editing else '":workspace_roots"={"."="read"}', rules)
            for path in ('"/usr/local/go"="read"', '"/modules"="read"', '/gocache"="write"'):
                self.assertEqual(path in rules, editing)
            if editing:
                (cwd / "probe").write_text(kwargs["input"])
                Path(command[-1]).write_text(kwargs["input"])
            return subprocess.CompletedProcess(command, 0, stdout="read")

        with mock.patch.object(agent.subprocess, "run", side_effect=probe), \
                mock.patch.object(controller.Controller, "once") as once:
            once.side_effect = lambda: self.assertEqual(len(checkouts), 2)
            self.assertEqual(controller.main(), 0)
            once.assert_called_once()
        self.assertTrue(all(not checkout.exists() for checkout in checkouts))

        def worker(command, **kwargs):
            self.assertEqual(command[0], "/usr/bin/systemd-run")
            self.assertIn("/usr/bin/bwrap", command)
            self.assertIn("exec", command)
            self.assertIn("--ignore-user-config", command)
            self.assertIn("--ignore-rules", command)
            output = Path(command[command.index("-o") + 1])
            rules = next(arg for arg in command if arg.startswith("permissions.sc.filesystem="))
            self.assertEqual(rules.replace(str(output.parent / "gocache"), "CACHE"), profiles.pop(0))
            output.write_text("{}")
            return subprocess.CompletedProcess(command, 0)

        checkout = self.home / "repo"
        checkout.mkdir()
        with mock.patch.object(agent.subprocess, "run", side_effect=worker):
            for editing in (False, True):
                agent.run_codex(checkout, "work", {}, editing=editing)
        self.assertFalse(profiles)

    def test_installed_claude_stays_hardened_and_never_runs_codex(self):
        self.install_engine("claude")
        with mock.patch.object(agent.subprocess, "run") as run, mock.patch.object(controller.Controller, "once") as once:
            self.assertEqual(controller.main(), 0)
            once.assert_called_once()
            run.assert_not_called()

    def test_late_outage_preserves_attempts_and_repairs_but_counts_jobs(self):
        self.install_engine("codex")
        app = controller.Controller(controller.load_config(self.config))
        app.state.update(attempts={"issue:5": 1}, repairs={"7": 2})
        app.auth_preflight = mock.Mock()
        app.labels = mock.Mock()
        app.detach_git_metadata = app.restore_git_metadata = mock.Mock()
        app.run = mock.Mock(return_value="sha")
        agent.ENGINE["name"] = "codex"

        def outage(command, **kwargs):
            if "exec" in command:
                output = Path(command[command.index("-o") + 1])
                output.write_text(json.dumps({"result": "blocked", "summary": "no tools"}))
                return subprocess.CompletedProcess(command, 0)
            self.assertIn("sandbox", command)
            return subprocess.CompletedProcess(command, 1, stderr="sandbox unavailable")

        with mock.patch.object(agent.subprocess, "run", side_effect=outage), self.assertRaises(agent.SandboxError):
            app.implement_issue({"number": 5})
        pull = {"number": 7, "headRefName": "agent/issue-5", "labels": [{"name": "agent:auto-merge"}]}
        with mock.patch.object(agent, "revise", side_effect=agent.SandboxError), self.assertRaises(agent.SandboxError):
            app.repair_agent_pull(pull, "sha", [])
        app.labels.assert_not_called()
        saved = json.loads(self.state.read_text())
        self.assertEqual(saved["attempts"], {"issue:5": 1})
        self.assertEqual(saved["repairs"], {"7": 2})
        self.assertEqual(saved["agent_jobs"], 2)
        self.assertEqual(saved["pending_repairs"]["7"]["sha"], "sha")
