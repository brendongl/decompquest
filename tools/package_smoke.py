#!/usr/bin/env python3
"""Opt-in local packaging gate; never downloads, signs, publishes or installs.

Requires Python cryptography. Verifies an explicitly trusted PUBLIC key and
executes only the native Linux asset, using --help and a fresh empty HOME.
These checks establish package consistency, not source authenticity.
"""
import argparse
import base64
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import struct
import subprocess
import tempfile
from urllib.parse import urlsplit

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PublicKey

FOOTER = b"DQRELEASEMETA01!"
MAX_BINARY = 128 << 20


def require(condition, message):
    if not condition:
        raise ValueError(message)


def strict_json(raw):
    def pairs(items):
        result = {}
        for key, value in items:
            require(key not in result, "duplicate JSON field")
            result[key] = value
        return result
    return json.loads(raw, object_pairs_hook=pairs)


def metadata(raw):
    require(raw.endswith(FOOTER) and len(raw) > 20, "missing metadata footer")
    length = struct.unpack(">I", raw[-20:-16])[0]
    require(0 < length <= 4096 and len(raw) > length + 20, "bad metadata size")
    boundary = len(raw) - length - 20
    meta = strict_json(raw[boundary:-20])
    require(meta["schema"] == 1, "unknown metadata schema")
    require(hashlib.sha256(raw[:boundary]).hexdigest() == meta["rawSHA256"], "raw binary hash mismatch")
    return boundary, meta


def verify_assets(directory, public_key):
    key = base64.b64decode(public_key, validate=True)
    require(len(key) == 32, "public key must contain 32 bytes")
    manifest_path = directory / "update-manifest.json"
    require(manifest_path.stat().st_size <= 1 << 20, "manifest too large")
    envelope = strict_json(manifest_path.read_bytes())
    payload = base64.b64decode(envelope["payload"], validate=True)
    signature = base64.b64decode(envelope["signature"], validate=True)
    Ed25519PublicKey.from_public_bytes(key).verify(signature, payload)
    manifest = strict_json(payload)
    require(datetime.fromisoformat(manifest["expires"].replace("Z", "+00:00")) > datetime.now(timezone.utc), "test manifest expired")
    require(type(manifest["sequence"]) is int and manifest["sequence"] > 0, "invalid sequence")
    require(re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?", manifest["version"]), "invalid version")
    platforms, names, assets = set(), set(), {}
    require(0 < len(manifest["assets"]) <= 6, "invalid asset count")
    for asset in manifest["assets"]:
        target = (asset["os"], asset["arch"])
        url = urlsplit(asset["url"])
        name = url.path.rsplit("/", 1)[-1]
        require(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", name), "unsafe filename")
        expected = "https://github.com/brendongl/decompquest/releases/download/" + manifest["version"] + "/" + name
        require(asset["url"] == expected, "unexpected asset URL")
        require(target not in platforms and name not in names, "duplicate asset")
        platforms.add(target)
        names.add(name)
        path = directory / name
        require(not path.is_symlink() and path.is_file(), "asset must be a regular file")
        require(0 < path.stat().st_size <= MAX_BINARY, "invalid asset size")
        raw = path.read_bytes()
        require(len(raw) == asset["size"] and hashlib.sha256(raw).hexdigest() == asset["sha256"], "signed asset hash/size mismatch")
        _, meta = metadata(raw)
        require((meta["os"], meta["arch"]) == target and meta["publicKey"] == public_key and meta["sequence"] == manifest["sequence"] and meta["version"] == manifest["version"][1:], "metadata differs from signed manifest")
        assets[target] = raw
        print("PASS signature-covered hash and metadata:", name)
    return assets


def startup_checks(raw):
    boundary, meta = metadata(raw)
    corrupted = bytearray(raw)
    # Last raw byte is outside ELF executable instructions/header in the Go
    # packages, so the loader still reaches our application integrity check.
    corrupted[boundary - 1] ^= 1
    altered = dict(meta, version=meta["version"] + "-tampered")
    encoded = json.dumps(altered, separators=(",", ":")).encode()
    variants = {"original": raw, "raw-byte-changed": bytes(corrupted),
                "trailer-stripped": raw[:boundary],
                "metadata-version-changed": raw[:boundary] + encoded + struct.pack(">I", len(encoded)) + FOOTER}
    with tempfile.TemporaryDirectory(prefix="decompquest-package-smoke-") as scratch:
        root = Path(scratch)
        for name, data in variants.items():
            case = root / name
            case.mkdir()
            binary, home, config = case / "app", case / "home", case / "config"
            home.mkdir()
            binary.write_bytes(data)
            binary.chmod(0o700)
            env = {"HOME": str(home), "XDG_CONFIG_HOME": str(home / "config"),
                   "PATH": "/usr/bin:/bin", "LANG": "C.UTF-8",
                   "HTTP_PROXY": "http://127.0.0.1:9", "HTTPS_PROXY": "http://127.0.0.1:9",
                   "ALL_PROXY": "http://127.0.0.1:9", "NO_PROXY": ""}
            result = subprocess.run([str(binary), "--help", "--data", str(config)],
                                    cwd=case, env=env, capture_output=True, timeout=15)
            output = (result.stdout + result.stderr).decode(errors="replace")
            if name == "original":
                require(result.returncode == 0 and "Usage of" in output, "original startup failed: " + output)
            else:
                require(result.returncode == 1 and "could not verify this download" in output,
                        name + " did not fail at application integrity gate: " + output)
            require(not config.exists() and not list(home.iterdir()), name + " created configuration before integrity/help gate")
            print("PASS isolated startup:", name)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--run", action="store_true", help="explicitly opt into native binary execution")
    parser.add_argument("--artifacts", required=True, type=Path)
    parser.add_argument("--public-key", required=True, help="trusted base64 raw32 PUBLIC key only")
    args = parser.parse_args()
    if not args.run:
        parser.error("pass --run to execute the isolated startup checks")
    require(platform.system() == "Linux", "startup gate currently requires Linux")
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
    require(arch is not None, "unsupported native architecture")
    assets = verify_assets(args.artifacts.resolve(), args.public_key)
    require(("linux", arch) in assets, "missing native Linux asset")
    startup_checks(assets[("linux", arch)])
    print("PASS packaging gate. Foreign binaries were not executed; no publication or installation performed.")


if __name__ == "__main__":
    main()
