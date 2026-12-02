#!/usr/bin/env python3
"""Opt-in Linux real-app updater smoke test; no releases or downloads.

Requires cached Go dependencies and Python cryptography. Test signing keys live
only in memory. All app data/binaries are under one fresh temporary directory.
"""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import platform
import secrets
import shutil
import signal
import socket
import subprocess
import tempfile
import time
import urllib.request
from datetime import datetime, timedelta, timezone


def encoded(value):
    return base64.b64encode(value).decode()


def poll(check, seconds=30):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            value = check()
            if value:
                return value
        except (OSError, ValueError):
            pass
        time.sleep(0.1)
    raise AssertionError("timed out waiting for isolated test app")


def stop_group(process):
    if process is None:
        return
    try:
        os.killpg(process.pid, signal.SIGTERM)
    except ProcessLookupError:
        pass
    try:
        process.wait(timeout=5)
    except subprocess.TimeoutExpired:
        os.killpg(process.pid, signal.SIGKILL)
        process.wait(timeout=5)


def run_case(root, old_binary, new_binary, key, arch, rollback=False):
    case = root / ("rollback" if rollback else "success")
    case.mkdir()
    data, work = case / "data", case / "work"
    data.mkdir()
    work.mkdir()
    home = case / "home"
    home.mkdir()
    config = {"setupDone": True, "timeFormat": "12h", "provider": "api",
              "workDir": str(work), "nickname": "Update fixture", "moneyCap": 3,
              "remoteMode": "off", "relayUrl": "", "statsOptIn": False,
              "linkCode": "fixture-code-long", "linkSecret": "f" * 64,
              "projects": [], "shiftActive": False}
    (data / "config.json").write_text(json.dumps(config))
    installed = case / "decompquest"
    shutil.copy2(old_binary, installed)
    old_digest = hashlib.sha256(installed.read_bytes()).hexdigest()
    staging = Path(tempfile.mkdtemp(prefix="decompquest-updater-", dir=case))
    helper, candidate = staging / "helper", staging / "candidate"
    shutil.copy2(old_binary, helper)
    if rollback:
        candidate.write_bytes(b"synthetic invalid executable\n")
    else:
        shutil.copy2(new_binary, candidate)
    candidate.chmod(0o700)
    payload = json.dumps({"version": "1.0.1-smoke", "sequence": 2,
        "expires": (datetime.now(timezone.utc) + timedelta(hours=1)).isoformat().replace("+00:00", "Z"),
        "assets": [{"os": "linux", "arch": arch,
            "url": "https://github.com/brendongl/decompquest/releases/download/1.0.1-smoke/test-app",
            "sha256": hashlib.sha256(candidate.read_bytes()).hexdigest(), "size": candidate.stat().st_size}]},
        separators=(",", ":")).encode()
    envelope = json.dumps({"payload": encoded(payload), "signature": encoded(key.sign(payload))}).encode()
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    args = ["--demo", "--no-window", "--disable-hand-in", "--data", str(data), "--port", str(port)]
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "HOME": str(home),
           "XDG_CONFIG_HOME": str(home), "SPARECYCLES_NO_TRAY": "1",
           "SPARECYCLES_DISABLE_HANDIN": "1", "HTTP_PROXY": "http://127.0.0.1:9",
           "HTTPS_PROXY": "http://127.0.0.1:9", "NO_PROXY": "127.0.0.1,localhost"}
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    def version_is(expected):
        with opener.open(f"http://127.0.0.1:{port}/api/ping", timeout=1) as response:
            return json.load(response).get("version") == expected
    parent = updater = None
    with (case / "process.log").open("wb") as log:
        try:
            parent = subprocess.Popen([str(installed), *args], env=env, stdout=log, stderr=log, start_new_session=True)
            poll(lambda: version_is("1.0.0-smoke"))
            baseline_config = (data / "config.json").read_bytes()
            nonce = secrets.token_hex(32)
            job = {"executable": str(installed), "candidate": str(candidate), "envelope": encoded(envelope),
                   "parentPID": parent.pid, "args": args, "nonce": nonce}
            job_path = staging / "job.json"
            job_path.write_text(json.dumps(job))
            job_path.chmod(0o600)
            journal = Path(str(installed) + ".update-journal.json")
            journal_data = {"envelope": encoded(envelope), "originalSHA256": old_digest}
            journal.write_text(json.dumps(journal_data))
            journal.chmod(0o600)
            updater = subprocess.Popen([str(helper), "--decompquest-update-helper", str(job_path)],
                env=env, stdout=log, stderr=log, start_new_session=True)
            parent.terminate()
            parent.wait(timeout=5)
            updater.wait(timeout=60)
            receipt = (staging / "result.txt").read_text()
            if rollback:
                assert "startup confirmed" not in receipt, receipt
                poll(lambda: version_is("1.0.0-smoke"))
                assert hashlib.sha256(installed.read_bytes()).hexdigest() == old_digest
                assert not (staging / "ready").exists()
                assert not Path(str(installed) + ".previous").exists()
            else:
                assert receipt == "Update installed and startup confirmed.", receipt
                poll(lambda: version_is("1.0.1-smoke"))
                assert (staging / "ready").read_text() == nonce
                assert hashlib.sha256(installed.read_bytes()).digest() == hashlib.sha256(new_binary.read_bytes()).digest()
            archives = list(case.glob("decompquest-recovery-*"))
            assert len(archives) == 1, archives
            assert json.loads((archives[0] / "update-journal.json").read_text()) == journal_data
            if not rollback:
                assert hashlib.sha256((archives[0] / "previous-app").read_bytes()).hexdigest() == old_digest
            assert not journal.exists(), "stale journal blocks the next update"
            assert not Path(str(installed) + ".previous").exists()
            assert (data / "config.json").read_bytes() == baseline_config, "configuration changed during update"
            print(f"PASS {'rollback' if rollback else 'replacement'}: actual app API, config preservation, recovery checks", flush=True)
        finally:
            stop_group(updater)
            stop_group(parent)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--run", action="store_true", help="explicitly compile and run isolated Linux fixture apps")
    options = parser.parse_args()
    if not options.run:
        parser.error("pass --run to opt in")
    if platform.system() != "Linux":
        parser.error("this smoke test supports Linux only; it does not verify Windows")
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
    from cryptography.hazmat.primitives import serialization
    key = Ed25519PrivateKey.generate()
    public = encoded(key.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw))
    repo = Path(__file__).resolve().parents[1]
    arch = subprocess.check_output(["go", "env", "GOARCH"], cwd=repo, text=True).strip()
    with tempfile.TemporaryDirectory(prefix="decompquest-update-smoke-") as temp:
        root = Path(temp)
        binaries = []
        for number in (0, 1):
            binary = root / f"app-{number}"
            flags = f"-X main.version=1.0.{number}-smoke -X main.updateSequence={number + 1} -X main.updatePublicKey={public} -X main.registryURL=http://127.0.0.1:9/catalog"
            env = dict(os.environ, GOPROXY="off", GOSUMDB="off", GOTOOLCHAIN="local", CGO_ENABLED="0")
            subprocess.run(["go", "build", "-buildvcs=false", "-ldflags", flags, "-o", str(binary), "./app"],
                           cwd=repo, env=env, check=True, timeout=180)
            binaries.append(binary)
        run_case(root, *binaries, key, arch)
        run_case(root, *binaries, key, arch, rollback=True)


if __name__ == "__main__":
    main()
