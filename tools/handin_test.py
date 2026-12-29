#!/usr/bin/env python3
"""The first-piece question and waiting states in a real browser. No AI, game files, GitHub or credentials.

Build the app with sending switched on, then:
  go build -ldflags "-X main.handInBuild=true -X main.githubClientID=test" -o /tmp/dq ./app
  python3 tools/handin_test.py --app-bin /tmp/dq [--shots folder]
"""
import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile

from playwright.sync_api import sync_playwright
from pwa_test import free_port, wait_for_app

REPO = "sh1ftmaker/fsa"


def rules(consent):
    entry = {"id": "fsa", "repo": REPO, "consent": consent, "maxOpen": 3, "batch": 3, "paused": False}
    if consent == "agreed":
        entry.update(consentUrl=f"https://github.com/{REPO}/issues/1", rules=["One source file per pull request"])
    return json.dumps({"schema": 1, "projects": [entry]})


def piece(number, status="ready"):
    return {"id": f"piece{number}", "project": "fsa", "unit": "u", "source": f"src/f{number}.cpp", "function": f"f{number}",
            "pretty": f"f{number}", "title": "Makes the torches flicker", "emoji": "🔥", "size": 120, "match": 100,
            "gainPct": 0.02, "status": status, "attempts": 1, "note": "", "started": "2026-12-25T08:00:00Z",
            "updated": "2026-12-25T09:00:00Z"}


def main():
    args = argparse.ArgumentParser()
    args.add_argument("--app-bin", required=True)
    args.add_argument("--shots")
    opts = args.parse_args()
    shots = Path(opts.shots) if opts.shots else None
    if shots:
        shots.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="decompquest-handin-") as folder, sync_playwright() as p:
        data = Path(folder)
        browser = p.chromium.launch()

        def visit(name, *, consent="agreed", pieces=1, config=None, change=None, check=None):
            """Start the app on prepared data and look at it on a desktop and a phone."""
            (data / "launch.json").write_text(rules(consent))
            (data / "handin.json").unlink(missing_ok=True)
            (data / "state.json").write_text(json.dumps({"weeklyPct": -1, "pieces": [piece(i) for i in range(pieces)]}))
            (data / "config.json").write_text(json.dumps({
                "setupDone": True, "workDir": str(data / "work"), "remoteMode": "off", "nickname": "Tester",
                "linkCode": "owl-TESTTESTTEST", "linkSecret": "x" * 32,
                "projects": [{"id": "fsa", "enabled": True, "gameOk": True, "gameFile": "game.iso"}], **(config or {})}))
            port = free_port()
            base = f"http://127.0.0.1:{port}/"
            proc = subprocess.Popen([str(Path(opts.app_bin).resolve()), "--data", folder, "--port", str(port), "--no-window", "--demo"],
                                    env={**os.environ, "SPARECYCLES_NO_TRAY": "1"}, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            try:
                wait_for_app(base, proc)
                for width, height in ((1440, 1000), (390, 844)):
                    page = browser.new_page(viewport={"width": width, "height": height})
                    errors = []
                    page.on("pageerror", lambda err: errors.append(str(err)))
                    page.route("https://**", lambda route: route.abort())
                    if change:
                        def edit(route):
                            answer = route.fetch()
                            body = answer.json()
                            change(body["handIn"])
                            route.fulfill(response=answer, json=body)
                        page.route("**/api/state", edit)
                    page.goto(base, wait_until="load")
                    page.wait_for_selector(".d" if width > 900 else ".m", state="visible")
                    card = page.locator(".handin:visible")
                    if check:
                        check(page, card, width)
                    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), f"{name} scrolls sideways at {width}"
                    if shots:
                        page.screenshot(path=str(shots / f"{name}-{width}.png"), full_page=width > 900)
                    assert not errors, errors
                    page.close()
            finally:
                proc.terminate()
                proc.wait(timeout=10)

        def text(*wanted, absent=()):
            def check(page, card, width):
                assert card.count() == 1, f"{card.count()} cards"
                shown = card.inner_text()
                for w in wanted:
                    assert w in shown, f"{w!r} not in {shown!r}"
                for w in absent:
                    assert w not in shown, f"{w!r} in {shown!r}"
            return check

        visit("no-consent", consent="none", check=text("Your first piece is verified.", "nothing is sent", absent=["GitHub", "Send it"]))
        visit("ask-signin", check=text("Your first piece is verified. Send it to the team?", "Sign in with GitHub", "Keep it here for now"))

        def waiting(hand):
            hand["flow"] = {"userCode": "WDJB-MJHT", "verifyUrl": "https://github.com/login/device", "status": "waiting"}
        visit("ask-code", change=waiting, check=text("WDJB-MJHT", "Open GitHub"))

        signed_in = {"githubToken": "not-a-real-token", "githubUser": "pixel-pal"}
        visit("ask-confirm", config=signed_in, check=text(REPO, "pixel-pal", "One source file per pull request", "Yes, send it as pixel-pal"))

        def full(hand):
            hand["projects"][0].update(code="full", text="Waiting: 3 of 3 DecompQuest pull requests are open for this game.", ready=2, sent=0, saidYes=True)
            hand["pieces"] = {k: {"state": "waiting", "text": hand["projects"][0]["text"]} for k in hand["pieces"]}

        def check_full(page, card, width):
            assert card.count() == 0
            if width < 900:
                page.locator('.tabbar [data-t="work"]').click()
            assert page.locator("text=3 of 3 DecompQuest pull requests are open").locator("visible=true").count() >= 1
            assert page.locator(".pill:visible", has_text="Verified · waiting").count() == 2
        visit("waiting-full", pieces=2, config=signed_in, change=full, check=check_full)

        # The real buttons: keep, change your mind, say yes, stop again.
        def buttons(page, card, width):
            if width < 900:
                return
            page.on("dialog", lambda d: d.accept())
            card.get_by_role("button", name="Keep it here for now").click()
            page.wait_for_function("S.handIn.projects[0].code === 'kept'")
            assert page.locator(".handin:visible").count() == 0
            page.locator('.handin-lines:visible [data-act="handin-ask"]').click()
            page.locator(".handin:visible").get_by_role("button", name="Yes, send it as pixel-pal").click()
            page.wait_for_function("S.handIn.projects[0].saidYes === true")
            saved = json.loads((data / "handin.json").read_text())
            assert saved["yes"]["fsa"]["repo"] == REPO and saved["yes"]["fsa"]["user"] == "pixel-pal"
            assert "not-a-real-token" not in page.evaluate("JSON.stringify(S)")
            page.locator('[data-act="settings"]:visible').click()
            page.wait_for_selector("text=Signed in to GitHub as pixel-pal.")
            if shots:
                page.locator(".modal").screenshot(path=str(shots / "settings.png"))
            page.get_by_role("button", name="Stop sending").click()
            page.wait_for_function("S.handIn.projects[0].saidYes === false")
        visit("buttons", config=signed_in, check=buttons)
        browser.close()
    print("hand-in UI ok")


if __name__ == "__main__":
    main()
