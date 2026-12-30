#!/usr/bin/env python3
"""End-to-end browser checks for a running DecompQuest Docker container.

Exercises the real desktop and phone UIs, mutating only reversible settings.
The key file is the container's persisted config.json; its value is never printed.
"""

from __future__ import annotations

import argparse
import json
import urllib.parse
import urllib.request
from pathlib import Path

from playwright.sync_api import sync_playwright

CONTROL_KEY = ""


def fetch_json(url: str) -> dict:
    with urllib.request.urlopen(url, timeout=5) as response:
        return json.load(response)


def post_json(base: str, path: str, payload: dict) -> dict:
    body = json.dumps(payload).encode()
    request = urllib.request.Request(
        urllib.parse.urljoin(base.rstrip("/") + "/", path),
        data=body,
        method="POST",
        headers={"Content-Type": "application/json", "X-SC": "1", "Origin": base.rstrip("/"), "X-SC-Key": CONTROL_KEY},
    )
    with urllib.request.urlopen(request, timeout=10) as response:
        return json.load(response)


def check(condition: bool, message: str) -> None:
    if not condition:
        raise AssertionError(message)
    print(f"PASS  {message}")


def main() -> None:
    global CONTROL_KEY
    parser = argparse.ArgumentParser()
    parser.add_argument("--local-url", required=True, help="loopback dashboard URL")
    parser.add_argument("--lan-url", required=True, help="LAN dashboard URL")
    parser.add_argument("--key-file", required=True, help="persisted config.json containing linkSecret")
    parser.add_argument("--artifacts-dir", required=True)
    args = parser.parse_args()

    local = args.local_url.rstrip("/")
    lan = args.lan_url.rstrip("/")
    artifacts = Path(args.artifacts_dir)
    artifacts.mkdir(parents=True, exist_ok=True)
    secret = json.loads(Path(args.key_file).read_text(encoding="utf-8"))["linkSecret"]
    CONTROL_KEY = secret
    original = fetch_json(local + "/api/state")["config"]
    changed_cpu = min(100, max(10, int(original["cpuPct"]) + (5 if int(original["cpuPct"]) <= 95 else -5)))

    page_errors: list[str] = []
    console_errors: list[str] = []

    try:
        with sync_playwright() as playwright:
            browser = playwright.chromium.launch(headless=True)

            desktop = browser.new_page(viewport={"width": 1440, "height": 1050})
            desktop.on("pageerror", lambda error: page_errors.append(str(error)))
            desktop.on("console", lambda message: console_errors.append(message.text) if message.type == "error" else None)
            desktop.goto(local + "/?k=" + urllib.parse.quote(secret, safe=""), wait_until="networkidle")
            check(desktop.locator(".d").is_visible(), "desktop dashboard renders")
            check(desktop.get_by_text("DecompQuest", exact=True).first.is_visible(), "desktop header renders")

            desktop.locator('.d [data-act="settings"]').click()
            check(desktop.get_by_role("heading", name="Settings").is_visible(), "Settings modal opens")
            cpu = desktop.locator("#s_cpuPct")
            cpu.fill(str(changed_cpu))
            desktop.wait_for_timeout(3500)
            check(cpu.input_value() == str(changed_cpu), "typed Settings value survives background refresh")
            desktop.get_by_role("button", name="Save").click()
            desktop.wait_for_timeout(250)
            check(fetch_json(local + "/api/state")["config"]["cpuPct"] == changed_cpu, "Settings save reaches the backend")

            desktop.locator('.d [data-act="schedule"]').click()
            check(desktop.get_by_role("heading", name="Stop by itself after").is_visible(), "Stop after pop-up opens")
            desktop.locator("#customh").fill("0.5")
            desktop.get_by_role("button", name="Set", exact=True).click()
            desktop.wait_for_timeout(250)
            scheduled = fetch_json(local + "/api/state")
            check(scheduled["config"]["shiftHours"] == 0.5, "custom shift timer reaches the backend")
            check(scheduled["shift"]["timeLeft"] == "", "saving the next duration does not start an off-shift countdown")
            desktop.get_by_role("button", name="Done").click()

            desktop.locator('.d [data-act="start"]').click()
            desktop.locator('.d [data-act="pause"]').wait_for(state="visible")
            check(fetch_json(local + "/api/state")["shift"]["active"], "Start shift works through the UI")
            desktop.locator('.d [data-act="pause"]').click()
            desktop.locator('.d [data-act="start"]').wait_for(state="visible")
            paused = fetch_json(local + "/api/state")["shift"]
            check(not paused["active"], "Pause shift works through the UI")
            check(paused["timeLeft"] == "", "paused shift has no contradictory time remaining")

            phone = browser.new_page(viewport={"width": 390, "height": 844})
            phone.on("pageerror", lambda error: page_errors.append(str(error)))
            phone.goto(local + "/?k=" + urllib.parse.quote(secret, safe=""), wait_until="networkidle")
            check(phone.locator(".m").is_visible() and not phone.locator(".d").is_visible(), "phone layout replaces desktop layout")
            for tab, heading in (("games", "My games"), ("work", "Everything my AI worked on"), ("community", "Community helpers")):
                phone.locator(f'.m [data-act="tab"][data-t="{tab}"]').click()
                check(phone.locator(".m").get_by_text(heading, exact=True).first.is_visible(), f"phone {tab} tab works")
            phone.locator('[data-act="tab"][data-t="shift"]').click()
            check(phone.get_by_text("Right now", exact=True).is_visible(), "phone Shift tab works")

            anonymous = browser.new_page(viewport={"width": 390, "height": 844})
            anonymous.goto(lan, wait_until="networkidle")
            check(anonymous.evaluate("S.canControl") is False, "LAN viewer without key is view-only")
            check(anonymous.locator('[data-act="start"], [data-act="pause"]').count() == 0, "view-only LAN page hides shift controls")

            controller = browser.new_page(viewport={"width": 390, "height": 844})
            controller.on("pageerror", lambda error: page_errors.append(str(error)))
            controller.goto(lan + "/?k=" + urllib.parse.quote(secret), wait_until="networkidle")
            check(controller.evaluate("S.canControl") is True, "LAN link key enables controls")
            check(controller.evaluate("S.canConfigure") is True, "direct LAN key permits safe configuration")
            gear = controller.locator('.m [data-act="settings"]')
            check(gear.is_visible(), "controlled phone dashboard exposes Settings")
            gear.click()
            check(controller.get_by_role("heading", name="Settings").is_visible(), "phone Settings modal opens over LAN")
            controller.get_by_role("button", name="Cancel").click()

            desktop.screenshot(path=str(artifacts / "desktop.png"), full_page=True)
            phone.screenshot(path=str(artifacts / "phone.png"), full_page=True)
            controller.screenshot(path=str(artifacts / "phone-lan-controlled.png"), full_page=True)
            browser.close()

        check(not page_errors, f"no browser page errors ({page_errors})")
        check(not console_errors, f"no desktop console errors ({console_errors})")
    finally:
        post_json(local, "api/config", {
            "cpuPct": original["cpuPct"],
            "shiftHours": original["shiftHours"],
            "remoteMode": original["remoteMode"],
        })
        post_json(local, "api/shift", {"action": "stop"})


if __name__ == "__main__":
    main()
