#!/usr/bin/env python3
"""Browser acceptance test for the embedded DecompQuest PWA.

The test starts the real Go app with an isolated data directory and port, then
uses a fresh Chromium context.  It intentionally mocks only the browser's
notification permission prompt/display surface; the manifest, service worker,
cache, API, UI click and offline navigation are real.

Run from anywhere:
    python3 tools/pwa_test.py
    python3 tools/pwa_test.py --app-bin dist/SpareCycles-linux-x64
    python3 tools/pwa_test.py --base-url http://127.0.0.1:6420  # configured dashboard
"""

from __future__ import annotations

import asyncio
import argparse
import json
import os
import signal
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

from playwright.async_api import async_playwright


ROOT = Path(__file__).resolve().parents[1]


def free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def wait_for_app(base: str, proc: subprocess.Popen[str], timeout: float = 90) -> None:
    deadline = time.monotonic() + timeout
    last_error: Exception | None = None
    while time.monotonic() < deadline:
        if proc.poll() is not None:
            output = proc.stdout.read() if proc.stdout else ""
            raise RuntimeError(f"DecompQuest exited with {proc.returncode}:\n{output}")
        try:
            with urllib.request.urlopen(base + "api/ping", timeout=1) as response:
                payload = json.load(response)
            if payload.get("app") == "sparecycles":
                return
        except Exception as error:  # startup includes a first Go compile
            last_error = error
        time.sleep(0.2)
    raise RuntimeError(f"DecompQuest did not start within {timeout}s: {last_error}")


def fetch_json(url: str) -> tuple[dict, str]:
    with urllib.request.urlopen(url, timeout=5) as response:
        return json.load(response), response.headers.get_content_type()


def check(condition: bool, message: str) -> None:
    if not condition:
        raise AssertionError(message)
    print(f"PASS  {message}")


NOTIFICATION_HARNESS = r"""
(() => {
  window.__scPermissionRequests = 0;
  window.__scPermission = 'default';
  window.__scNotifications = [];

  if ('Notification' in window) {
    try {
      Object.defineProperty(Notification, 'permission', {
        configurable: true,
        get: () => window.__scPermission
      });
    } catch (_) {}
    Notification.requestPermission = async () => {
      window.__scPermissionRequests += 1;
      window.__scPermission = 'granted';
      return 'granted';
    };
  }

  if ('ServiceWorkerRegistration' in window) {
    try {
      Object.defineProperty(ServiceWorkerRegistration.prototype, 'showNotification', {
        configurable: true,
        value: async function(title, options) {
          window.__scNotifications.push({title, options: options || {}});
        }
      });
    } catch (_) {}
  }
})();
"""


async def browser_checks(base: str) -> None:
    async with async_playwright() as pw:
        browser = await pw.chromium.launch(headless=True)
        context = await browser.new_context()
        await context.add_init_script(NOTIFICATION_HARNESS)
        page = await context.new_page()

        async def accept_dialog(dialog) -> None:
            await dialog.accept()

        page.on("dialog", accept_dialog)
        await page.goto(base, wait_until="networkidle")

        # Chromium parses the real linked manifest.  Protocol errors catch bad
        # JSON, bad icon declarations and an unreachable manifest URL.
        cdp = await context.new_cdp_session(page)
        parsed = await cdp.send("Page.getAppManifest")
        errors = parsed.get("errors", [])
        check(not errors, f"Chromium accepts the linked manifest ({errors!r})")

        # Registration is asynchronous; wait for activation, then reload once
        # so the page is genuinely under service-worker control.
        await page.wait_for_function("navigator.serviceWorker && navigator.serviceWorker.ready")
        await page.reload(wait_until="networkidle")
        await page.wait_for_function("navigator.serviceWorker.controller !== null")
        check(
            await page.evaluate("navigator.serviceWorker.controller.scriptURL.endsWith('/sw.js')"),
            "the page is controlled by sw.js after reload",
        )

        cached_urls = await page.evaluate(
            """async () => {
              const out = [];
              for (const name of await caches.keys()) {
                for (const request of await (await caches.open(name)).keys()) out.push(request.url);
              }
              return out;
            }"""
        )
        check(any(url.endswith("/index.html") for url in cached_urls), "the offline app shell is cached")
        check(not any("/api/" in url for url in cached_urls), "no /api/ response is stored in CacheStorage")

        # Merely loading the app or opening Settings must not ask permission.
        check(await page.evaluate("window.__scPermissionRequests") == 0, "page load does not request notification permission")
        await page.click("[data-act=settings]")
        check(await page.evaluate("window.__scPermissionRequests") == 0, "opening Settings does not request notification permission")

        # This click is the explicit user action.  The harness grants permission
        # and records ServiceWorkerRegistration.showNotification calls.
        await page.click("[data-act=enablenotify]")
        await page.wait_for_function("window.__scPermissionRequests === 1")
        await page.wait_for_function("window.__scNotifications.length >= 1")
        check(await page.evaluate("window.__scPermissionRequests") == 1, "Enable notifications requests permission exactly once")
        titles = await page.evaluate("window.__scNotifications.map(n => n.title)")
        check("Notifications are on" in titles, "granted permission uses the service-worker notification path")
        check(
            await page.evaluate("localStorage.getItem('sparecycles.notifications')") == "on",
            "notification opt-in persists in browser storage",
        )

        # Prove that a real state transition, not only the opt-in confirmation,
        # produces a notification through the same path.
        await page.evaluate(
            """async () => {
              const response = await fetch('api/shift', {
                method: 'POST',
                headers: {'Content-Type': 'application/json', 'X-SC': '1'},
                body: JSON.stringify({action: 'start'})
              });
              if (!response.ok) throw new Error(await response.text());
              await refresh();
            }"""
        )
        await page.wait_for_function("window.__scNotifications.some(n => n.title === 'Shift started')")
        check(True, "a real shift-state transition produces a notification")
        await page.evaluate(
            """async () => {
              await fetch('api/shift', {
                method: 'POST', headers: {'Content-Type': 'application/json', 'X-SC': '1'},
                body: JSON.stringify({action: 'stop'})
              });
            }"""
        )

        # Offline navigation must come from the worker cache, while the failed
        # API call makes the UI show an honest offline state rather than stale
        # live data or a blank page.
        await context.set_offline(True)
        await page.reload(wait_until="domcontentloaded")
        await page.wait_for_selector("text=DecompQuest is closed", timeout=10_000)
        check(True, "offline navigation renders the cached shell and offline state")

        # The same page, still open, when the program is closed: it says so, says what to do, and recovers.
        await context.set_offline(False)
        await page.wait_for_selector("text=DecompQuest is closed", state="detached", timeout=15_000)
        before = await page.inner_text("#app")
        await context.set_offline(True)
        await page.wait_for_selector("text=DecompQuest is closed", timeout=25_000)
        said = await page.inner_text("#app")
        check("Open DecompQuest" in said and "Start" not in said.replace("Start menu", ""), "a closed app replaces the dashboard and its buttons")
        await context.set_offline(False)
        await page.wait_for_selector("text=DecompQuest is closed", state="detached", timeout=15_000)
        check(len(before) > 40 and len(await page.inner_text("#app")) > 40, "the open page comes back by itself")

        # A slow state read must not hide Pause while the service still answers.
        stalled = asyncio.Event()

        async def hold_state(_route):
            # Leave the request unanswered. The page's timeout aborts it.
            stalled.set()

        await page.evaluate("async () => { await api('api/shift', {action:'start'}); await refresh(); }")
        await page.wait_for_selector("[data-act=pause]")
        await page.route("**/api/state", hold_state)
        await page.wait_for_selector("text=Dashboard unavailable", timeout=15_000)
        check(stalled.is_set() and "DecompQuest is closed" not in await page.inner_text("#app"),
              "a stalled state poll does not imply shutdown")
        async with page.expect_response("**/api/shift") as stopped:
            await page.click("[data-act=pause]")
        response = await stopped.value
        check(response.ok and response.request.post_data_json == {"action": "stop"},
              "Pause reaches the running service without a state response")
        await page.wait_for_selector("text=DecompQuest confirmed your Pause request.")

        # If neither endpoint answers, repeated timeouts must remove dead controls.
        stalled.clear()
        await page.route("**/api/ping", hold_state)
        await page.evaluate("refresh()")
        await page.wait_for_selector("text=DecompQuest is closed", timeout=20_000)
        check(stalled.is_set() and not await page.locator("#app button").count(), "unanswered polls replace dead controls")
        await page.unroute("**/api/ping", hold_state)
        await page.unroute("**/api/state", hold_state)
        await page.wait_for_selector("[data-act=settings]", timeout=15_000)
        await page.wait_for_selector("[data-act=start]", timeout=15_000)
        check("DecompQuest is closed" not in await page.inner_text("#app"), "polling recovers after a stalled connection")

        await context.close()
        await browser.close()


async def acceptance_checks(base: str) -> None:
    manifest, content_type = await asyncio.to_thread(fetch_json, base + "manifest.json")
    check(content_type in {"application/json", "application/manifest+json"}, "manifest has a JSON content type")
    check(bool(manifest.get("name") or manifest.get("short_name")), "manifest declares an app name")
    check(bool(manifest.get("start_url")), "manifest declares start_url")
    check(manifest.get("display") in {"standalone", "fullscreen", "minimal-ui", "window-controls-overlay"}, "manifest uses an installable display mode")
    sizes = {icon.get("sizes") for icon in manifest.get("icons", [])}
    check({"192x192", "512x512"}.issubset(sizes), "manifest declares 192px and 512px icons")
    for icon in manifest.get("icons", []):
        with urllib.request.urlopen(base + icon["src"], timeout=5) as response:
            check(response.status == 200, f"manifest icon is reachable: {icon['src']}")
    await browser_checks(base)


async def main(base_override: str | None = None, app_bin: str | None = None) -> None:
    if base_override:
        base = base_override.rstrip("/") + "/"
        await acceptance_checks(base)
        return

    port = free_port()
    base = f"http://127.0.0.1:{port}/"
    with tempfile.TemporaryDirectory(prefix="sparecycles-pwa-") as temp:
        data = Path(temp) / "data"
        data.mkdir()
        # json.Unmarshal overlays this on the app defaults, so all unrelated
        # config remains realistic while the test starts directly on dashboard.
        (data / "config.json").write_text(
            json.dumps({"setupDone": True, "consentAt": "2026-01-01T00:00:00Z", "nickname": "PWA Test", "remoteMode": "off", "shiftActive": False}),
            encoding="utf-8",
        )
        env = os.environ.copy()
        env["SPARECYCLES_NO_TRAY"] = "1"
        command = (
            [str(Path(app_bin).resolve())]
            if app_bin
            else ["go", "run", "./app"]
        )
        command.extend(["--port", str(port), "--data", str(data), "--demo", "--no-window"])
        proc = subprocess.Popen(
            command,
            cwd=ROOT,
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
            start_new_session=True,
        )
        try:
            await asyncio.to_thread(wait_for_app, base, proc)

            await acceptance_checks(base)
        finally:
            if proc.poll() is None:
                os.killpg(proc.pid, signal.SIGTERM)
                try:
                    proc.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    os.killpg(proc.pid, signal.SIGKILL)
                    proc.wait(timeout=5)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--base-url", help="test an already running DecompQuest instance")
    parser.add_argument("--app-bin", help="start and test this built app binary instead of go run")
    args = parser.parse_args()
    try:
        asyncio.run(main(args.base_url, args.app_bin))
    except Exception as error:
        print(f"FAIL  {type(error).__name__}: {error}", file=sys.stderr)
        raise
