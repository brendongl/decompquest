"""Regression checks for an isolated demo Docker container with network blocked.

Never point this at a real user's service. It checks invalid settings and access
boundaries, then runs an update check which must fail through the blocked proxy.
"""
import argparse
import json
from pathlib import Path
import time
import urllib.error
import urllib.request


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--local-url", required=True)
    parser.add_argument("--lan-url", required=True)
    parser.add_argument("--configured", action="store_true")
    parser.add_argument("--key-file", required=True, type=Path)
    args = parser.parse_args()
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    control_key = json.loads(args.key_file.read_text())["linkSecret"]

    def request(base, path, body=None, headers=None):
        supplied = {"Content-Type": "application/json", "X-SC": "1", "Origin": base}
        if base == args.local_url:
            supplied["X-SC-Key"] = control_key
        if headers is not None:
            supplied = headers
        req = urllib.request.Request(base + path, data=None if body is None else json.dumps(body).encode(), headers=supplied)
        try:
            response = opener.open(req, timeout=5)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            return response.status, json.load(response)

    def check(ok, message):
        if not ok:
            raise AssertionError(message)
        print("PASS", message, flush=True)

    _, before = request(args.local_url, "/api/state")
    for patch in [{"moneyCap": 0}, {"moneyCap": -1}, {"moneyCap": None}, {"diskGB": 0}, {"diskGB": -1}, {"diskGB": "20"}, {"cpuPct": "invalid"}]:
        code, response = request(args.local_url, "/api/config", patch)
        check(code == 400 and bool(response.get("error")), "invalid settings refused: " + json.dumps(patch))
    _, after = request(args.local_url, "/api/state")
    check(before["config"] == after["config"], "rejected settings leave configuration unchanged")
    check("must be set in Docker" in after["machine"]["method"], "no false hard-limit claim")
    for path, body in [("/api/config", {"cpuPct": 10}), ("/api/library/start", {"path": "/data/work"}), ("/api/update/check", {}), ("/api/update/install", {})]:
        check(request(args.lan_url, path, body)[0] == 403, "unkeyed LAN cannot call " + path)
    check(request(args.local_url, "/api/config", {"cpuPct": 10}, {"Content-Type": "application/json"})[0] == 403, "missing dashboard header rejected")
    check(request(args.local_url, "/api/config", {"cpuPct": 10}, {"Content-Type": "application/json", "X-SC": "1", "Origin": "https://untrusted.invalid"})[0] == 403, "foreign origin rejected")
    check(request(args.local_url, "/api/update/install", {})[0] == 403, "network browser cannot replace Docker executable even with key")
    check(request(args.local_url, "/api/library/start", {"path": "relative/path"})[0] == 400, "relative library path rejected")
    check(request(args.local_url, "/api/library/start", {"path": "/data/work"})[0] == 400, "work folder cannot be scanned as original games")
    check(request(args.local_url, "/api/game/upload?project=nonexistent&name=test.iso", {})[0] == 404, "unknown game upload rejected")
    _, prior = request(args.local_url, "/api/update")
    check(prior["configured"] == args.configured, "compiled update key configuration is correct")
    check(request(args.local_url, "/api/update/check", {})[0] == 200, "update check accepted")
    deadline = time.monotonic() + 40
    while time.monotonic() < deadline:
        _, state = request(args.local_url, "/api/update")
        if not state["checking"] and state["checkedAt"] != prior["checkedAt"]:
            break
        time.sleep(.1)
    else:
        raise AssertionError("update check did not finish")
    expected = "Could not reach" if args.configured else "not configured"
    check(expected in state["message"] and "Docker manager" in state["message"] and not state["available"], "Docker preserves actual update failure and next step")
    _, final = request(args.local_url, "/api/state")
    check(before["config"] == final["config"], "all negative checks preserve configuration")


if __name__ == "__main__":
    main()
