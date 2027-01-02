#!/usr/bin/env python3
"""Reject common private-data and secret mistakes in tracked public files."""

from __future__ import annotations

import ipaddress
import re
import subprocess
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
MAX_FILE = 5 * 1024 * 1024
BINARY_ALLOW = {
    ".gif",
    ".ico",
    ".png",
    ".syso",
    ".woff2",
}
TEXT_PATTERNS = {
    "absolute user home path": re.compile(r"/(?:home|Users)/[A-Za-z0-9._-]+/"),
    "private key": re.compile(r"-----BEGIN (?:RSA |EC |OPENSSH )?PRIVATE KEY-----"),
}
IPV4_CANDIDATE = re.compile(r"(?<![0-9])(?:[0-9]{1,3}\.){3}[0-9]{1,3}(?![0-9])")
PRIVATE_NETWORKS = tuple(
    ipaddress.ip_network(network) for network in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")
)
HOME_PATH_ALLOW = {"mockups/m8.html"}
IPV4_ALLOW = {"tools/ci/privacy_scan.py"}


def tracked_files() -> list[str]:
    output = subprocess.check_output(["git", "ls-files", "-z"], cwd=ROOT)
    return [name.decode() for name in output.split(b"\0") if name]


def main() -> int:
    failures: list[str] = []
    for name in tracked_files():
        path = ROOT / name
        if path.is_symlink():
            failures.append(f"{name}: symbolic links are not allowed in the public repository")
            continue
        if not path.is_file():
            continue
        size = path.stat().st_size
        suffix = path.suffix.lower()
        if size > MAX_FILE and suffix not in BINARY_ALLOW:
            failures.append(f"{name}: tracked file is larger than 5 MiB")
        if suffix in BINARY_ALLOW:
            continue
        try:
            text = path.read_text(encoding="utf-8")
        except UnicodeDecodeError:
            failures.append(f"{name}: unapproved binary file type")
            continue
        for label, pattern in TEXT_PATTERNS.items():
            if label == "absolute user home path" and name in HOME_PATH_ALLOW:
                continue
            if pattern.search(text):
                failures.append(f"{name}: possible {label}")
        for candidate in (() if name in IPV4_ALLOW else IPV4_CANDIDATE.findall(text)):
            try:
                address = ipaddress.ip_address(candidate)
            except ValueError:
                continue
            if any(address in network for network in PRIVATE_NETWORKS):
                failures.append(f"{name}: possible private IPv4 address")
                break
    if failures:
        print("Public privacy scan failed:", file=sys.stderr)
        for failure in failures:
            print(f"- {failure}", file=sys.stderr)
        return 1
    print("Public privacy scan passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
