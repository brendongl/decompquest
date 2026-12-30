#!/usr/bin/env python3
"""Play the one-minute demo in a real browser on a fresh install.

Checks: ends inside 60 seconds with every block matched, talks only to the app itself, a changed number
fails, a view-only visitor is refused politely, settings are untouched and the last button returns to setup.
"""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time

from playwright.sync_api import sync_playwright

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from pwa_test import free_port, wait_for_app  # noqa: E402


def play(page, base):
    seen, errors = [], []
    page.on("request", lambda r: seen.append(r.url))
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.goto(base)
    page.wait_for_function("S !== null")
    config = page.evaluate("JSON.stringify(S.config)")
    began = time.monotonic()
    page.evaluate("document.body.insertAdjacentHTML('beforeend', '<button data-act=demo id=opendemo>x</button>')")
    page.click("#opendemo")
    page.wait_for_selector(".demo-code")
    assert "Recorded AI answer" in page.inner_text(".demo-work"), "Every answer must be labelled as recorded"
    page.wait_for_selector(".demo-go", timeout=60_000)
    spent = time.monotonic() - began
    assert spent < 60, f"The demo took {spent:.0f} seconds"
    assert page.locator(".sq").count() == page.locator(".sq.ok").count() >= 8
    assert page.inner_text(".demo-go") == "Now do it for a real game"
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), "Page is wider than the screen"
    page.click('[data-try="hop"]')
    page.fill("#demo-edit", page.input_value("#demo-edit").replace("-58", "-59"))
    page.click('[data-try="check"]')
    page.wait_for_selector(".demo-verdict.miss")
    assert "1 number different" in page.inner_text(".demo-verdict") and page.locator(".sq.own").count() == 1
    page.click('[data-try="undo"]')
    page.wait_for_selector(".demo-verdict.ok")
    page.click('.demo-back [data-act="demoreal"]')
    page.wait_for_selector("#dq-demo", state="detached")
    page.wait_for_selector(".wiz h1")
    page.wait_for_function("step === 'find'")  # "a real game" goes straight to looking for games
    assert page.evaluate("JSON.stringify(S.config)") == config, "Settings changed"
    outside = [u for u in seen if not u.startswith((base, "data:"))]
    assert not outside, f"The demo contacted {outside}"
    assert not errors, errors
    return spent


def main():
    args = argparse.ArgumentParser()
    args.add_argument("--app-bin", required=True)
    args.add_argument("--width", type=int, help="play at this one width only (1440, 390 or 1280); all by default")
    opts = args.parse_args()
    with tempfile.TemporaryDirectory(prefix="decompquest-demo-") as folder:
        port = free_port()
        base = f"http://127.0.0.1:{port}/"
        proc = subprocess.Popen([str(Path(opts.app_bin).resolve()), "--data", folder, "--port", str(port),
                                 "--no-window", "--demo"], env={**os.environ, "SPARECYCLES_NO_TRAY": "1"},
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        try:
            wait_for_app(base, proc)
            with sync_playwright() as p:
                browser = p.chromium.launch()
                for width, height, motion in [(1440, 900, "no-preference"), (390, 844, "no-preference"), (1280, 720, "reduce")]:
                    if opts.width not in (None, width):
                        continue
                    page = browser.new_page(viewport={"width": width, "height": height}, reduced_motion=motion)
                    print(f"PASS {width}px, motion {motion}: finished in {play(page, base):.0f} s")
                    page.close()
                # a visitor with a view-only link: the same page, seen as remote and without the key
                page = browser.new_page(extra_http_headers={"X-SC-Remote": "1"})
                page.goto(base)
                page.wait_for_function("S !== null")
                assert not page.evaluate("S.canControl")
                page.evaluate("DQ.actions.demo()")
                page.wait_for_selector(".demo-end")
                assert "can only watch" in page.inner_text(".demo-end")
                page.click('.demo-end [data-act="demodone"]')
                page.wait_for_selector("#dq-demo", state="detached")
                print("PASS view-only visitor cannot run the compiler")
                browser.close()
        finally:
            proc.terminate()
            proc.wait(10)


if __name__ == "__main__":
    main()
