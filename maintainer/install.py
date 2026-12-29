#!/usr/bin/env python3
"""Install the bounded controller as a user timer without storing a GitHub token."""

from __future__ import annotations

import argparse
import json
import os
import shutil
import subprocess
from pathlib import Path


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--repo", required=True, help="GitHub repository as owner/name")
    parser.add_argument("--github-login", help="expected gh login; defaults to the current authenticated login")
    parser.add_argument("--interval", default="10m")
    parser.add_argument("--no-start", action="store_true")
    args = parser.parse_args()
    source = Path(__file__).resolve().parent
    claude = shutil.which("claude")
    if not claude and not shutil.which("codex"):
        raise SystemExit("Neither Claude Code nor Codex is on PATH; install and sign in to one first")
    claude = str(Path(claude).resolve()) if claude else "claude"
    home = Path.home()
    install_dir = home / ".local/lib/spare-cycles-maintainer"
    config_dir = home / ".config/spare-cycles-maintainer"
    state_dir = home / ".local/state/spare-cycles-maintainer"
    unit_dir = home / ".config/systemd/user"
    for directory in (install_dir, config_dir, state_dir, unit_dir):
        directory.mkdir(parents=True, exist_ok=True)
    for name in ("__init__.py", "agent.py", "controller.py", "policy.py", "script_reader.py"):
        shutil.copy2(source / name, install_dir / name)
    github_login = args.github_login
    if not github_login:
        github_login = json.loads(subprocess.check_output(["gh", "api", "user"], text=True))["login"]
    config_path = config_dir / "config.json"
    previous = json.loads(config_path.read_text(encoding="utf-8")) if config_path.exists() else {}
    config = {
        "repo": args.repo,
        "github_login": github_login,
        "state_dir": str(state_dir),
        "max_items_per_run": 2,
        "max_attempts_per_item": 3,
        "max_agent_jobs_per_day": 6,
    }
    # Settings the owner changed (engine, full_auto, scout, caps) survive a reinstall.
    config.update({key: value for key, value in previous.items() if key not in ("repo", "github_login", "state_dir")})
    codex = shutil.which("codex")
    if not shutil.which("claude"):
        config.setdefault("engine", "codex")
    config_path.write_text(json.dumps(config, indent=2) + "\n", encoding="utf-8")
    config_path.chmod(0o600)
    # PrivateTmp is invisible to the separate Codex unit. Share only job directories
    # from a private runtime directory, removed when the controller exits.
    service = f"""[Unit]
Description=Spare Cycles bounded public maintainer
After=network-online.target

[Service]
Type=oneshot
ExecStart=/usr/bin/python3 {install_dir / 'controller.py'} --config {config_path}
Environment=PYTHONDONTWRITEBYTECODE=1
Environment=SPARE_CYCLES_CLAUDE={claude}
Environment=SPARE_CYCLES_CODEX={Path(codex).resolve() if codex else 'codex'}
Environment=SPARE_CYCLES_CODEX_SERVICE=1
RuntimeDirectory=spare-cycles-maintainer
RuntimeDirectoryMode=0700
Environment=TMPDIR=%t/spare-cycles-maintainer
Environment=PATH={os.environ.get('PATH', '/usr/local/bin:/usr/bin:/bin')}
Nice=10
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ReadWritePaths={state_dir} -{home / '.claude'} -{home / '.codex'}
ProtectHome=read-only
LockPersonality=yes
TimeoutStartSec=3h
"""
    timer = f"""[Unit]
Description=Run the Spare Cycles maintainer on a bounded interval

[Timer]
OnActiveSec=2m
OnUnitActiveSec={args.interval}
RandomizedDelaySec=90
Persistent=true

[Install]
WantedBy=timers.target
"""
    (unit_dir / "spare-cycles-maintainer.service").write_text(service, encoding="utf-8")
    (unit_dir / "spare-cycles-maintainer.timer").write_text(timer, encoding="utf-8")
    subprocess.run(["systemctl", "--user", "daemon-reload"], check=True)
    if not args.no_start:
        subprocess.run(["systemctl", "--user", "enable", "--now", "spare-cycles-maintainer.timer"], check=True)
    print(f"Installed controller for {args.repo}; state is in {state_dir}")


if __name__ == "__main__":
    main()
