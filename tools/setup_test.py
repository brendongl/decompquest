#!/usr/bin/env python3
"""Real embedded UI regression checks; fake only XHR timing for slow-disc states.

Runs the app in demo mode with fresh storage: no AI, game files or credentials.
"""
import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import sync_playwright
from pwa_test import free_port, wait_for_app


ROOT = Path(__file__).resolve().parents[1]


def synthetic_disc(code):
    """A made-up GameCube disc label. Contains no game data."""
    disc = bytearray(0x20000)
    disc[:6] = code.encode()
    disc[0x1c:0x20] = bytes.fromhex("C2339F3D")
    disc[0x20:0x2f] = b"Synthetic Quest"
    return bytes(disc)


def check_first_run(browser, app_bin, width, height):
    """First open to a running shift: at most 6 clicks and no typing, with the defaults.

    Real: folder suggestions, Dolphin settings, scan, exact match, copy-in, limits, notice, shift state.
    Faked: the catalogue's checksums (so harmless files match) and the AI tool's sign-in.
    """
    with tempfile.TemporaryDirectory(prefix="decompquest-first-run-") as folder:
        home = Path(folder) / "home"
        games = home / "Emulators" / "My discs"
        games.mkdir(parents=True)
        (home / "Downloads").mkdir()
        dolphin = home / ".config" / "dolphin-emu"
        dolphin.mkdir(parents=True)
        (dolphin / "Dolphin.ini").write_text(f"[General]\nISOPaths = 1\nISOPath0 = {games}\n")
        program = b"synthetic program, not a game"
        (games / "racer.dol").write_bytes(program)
        (games / "<img id=file-injection>.iso").write_bytes(synthetic_disc("GMSP01"))
        catalogue = json.loads((ROOT / "app" / "projects.json").read_text())
        # Two teams for one game version. The fixture marks them workable itself, so the test
        # does not depend on which real projects can be built this week.
        forks = [p for p in catalogue if not p["finished"] and p["version"] == "GFZE01" and p.get("pin")]
        assert len(forks) > 1, "fixture needs a game version with several teams"
        for project in forks:
            project["supported"] = True
            project.pop("supportNote", None)
            project["sha1"] = hashlib.sha1(program).hexdigest()
        forks[0]["game"] = "Racer <img id=game-injection>"
        forks[1]["game"] = forks[0]["game"]
        data = Path(folder) / "data"
        data.mkdir()
        (data / "projects.json").write_text(json.dumps(catalogue))
        (data / "config.json").write_text(json.dumps({"remoteMode": "off", "workDir": str(home / "work")}))
        port = free_port()
        base = f"http://127.0.0.1:{port}/"
        # The dead proxy keeps the run offline, so the fixture catalogue is used.
        env = {**os.environ, "HOME": str(home), "XDG_CONFIG_HOME": "", "DOLPHIN_EMU_USERPATH": "",
               "HTTP_PROXY": "http://127.0.0.1:9", "HTTPS_PROXY": "http://127.0.0.1:9", "SPARECYCLES_NO_TRAY": "1"}
        proc = subprocess.Popen([str(Path(app_bin).resolve()), "--data", str(data), "--port", str(port),
                                 "--no-window", "--demo"], env=env, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, text=True)
        try:
            wait_for_app(base, proc)
            page = browser.new_page(viewport={"width": width, "height": height})
            errors, clicks, signed = [], [], []
            page.on("pageerror", lambda err: errors.append(str(err)))
            page.route("**/api/provider", lambda route: route.fulfill(json={
                "claude": {"installed": bool(signed), "loggedIn": bool(signed)},
                "codex": {"installed": False, "loggedIn": False}, "install": {}, "login": {}}))
            page.route("**/api/provider/install", lambda route: (signed.append(1), route.fulfill(json={"ok": True})))

            def click(selector):
                page.locator(selector).first.click()
                clicks.append(selector)

            def fits():
                assert "${" not in page.locator("#app").inner_text(), "unfinished template text on screen"
                wide = page.evaluate("[...document.querySelectorAll('#app *')].filter(e => e.getBoundingClientRect().right > innerWidth + 1).map(e => e.outerHTML.slice(0, 120))")
                assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), f"screen is wider than the window: {wide[:3]}"

            page.goto(base, wait_until="networkidle")
            assert page.evaluate("!S.config.setupDone && !S.config.consentAt && S.config.handIn === ''")
            page.evaluate("delete DQ.actions.demo; render()")
            assert page.locator('[data-act="demo"]').count() == 0, "no demo button without a demo"
            page.evaluate("DQ.actions.demo = () => {}; render()")
            assert page.locator('[data-act="demo"]').count() == 1
            assert "Not affiliated with or endorsed by" in page.locator("#app").inner_text()
            fits()
            page.evaluate("W.folders = null; W.library = null; step = 'find'; render()")
            assert "Looking for your game folders" in page.locator("#app").inner_text()
            fits()
            page.evaluate("step = 'first'; render()")
            click('[data-act="findgames"]')
            page.wait_for_selector(".folder.sel")
            assert page.locator(".folder.sel .path").all_inner_texts() == [str(games)], "only Dolphin's folder is ticked"
            assert page.evaluate("api('api/library/status', {}).then(s => !s.running && s.checked === 0)"), "nothing is opened before Scan"
            fits()
            click('[data-act="libraryscan"]')
            page.wait_for_selector('[data-act="usematches"]')
            assert page.locator("h1").inner_text() == "You can help this game"
            assert page.locator(".proj").count() == 1, "one row per game, not one per team"
            assert page.locator(".proj .chk.on").count() == 1, "matches start ticked"
            assert page.locator("#game-injection, #file-injection").count() == 0
            page.locator('details.how summary').click()
            page.wait_for_timeout(3300)
            assert page.evaluate("document.querySelector('details.how').open"), "an opened explanation must stay open"
            page.locator('details.how summary').click()
            page.go_back()
            page.wait_for_function("step === 'find'")  # the browser's own Back is one step, not out of the app
            page.evaluate("go('matches')")
            page.locator('[data-act="unused"]').click()
            assert "European version" in page.locator(".leftout").inner_text()
            assert page.locator("#file-injection").count() == 0
            page.locator('[data-act="otherteams"]').click()
            first = page.evaluate("[...W.selected][0]")
            page.locator('[data-act="useteam"]').first.click()
            second = page.evaluate("[...W.selected]")
            assert len(second) == 1 and second[0] != first, "choosing another team swaps it, never adds it"
            page.locator('[data-act="showlist"]').click()  # looking at the full list keeps the tick
            page.wait_for_selector(".wiz-list")
            page.evaluate("W.selected.add(S.projects.find(p => isAvailable(p) && !W.selected.has(p.id)).id); render()")  # ticked, then left with Back
            page.locator('[data-act="back"]').click()
            page.wait_for_selector('[data-act="usematches"]')
            assert page.evaluate("[...W.selected]") == second and page.locator('[data-act="usematches"]').is_enabled()
            nav = page.locator('[data-act="usematches"]').bounding_box()
            assert nav and nav["y"] + nav["height"] <= height and nav["x"] + nav["width"] <= width
            fits()
            click('[data-act="usematches"]')
            page.wait_for_selector('[data-act="install"][data-p="claude"]')
            text = page.locator("#app").inner_text()
            assert "free helper app: Claude Code or Codex" in text and "Continue" in text and "grey area for your account" in text and "We never see your password" in text
            assert "API key" in text
            fits()
            page.locator(".provs .risk").click()
            assert page.evaluate("step") == "ai" and not page.evaluate("W.aiBusy || (W.provider.claude || {}).loggedIn"), "reading the warning must not connect Claude"
            click('[data-act="install"][data-p="claude"]')
            page.wait_for_selector("#consent")
            page.wait_for_function("W.advice && W.advised")
            risk = page.locator(".warnbox").inner_text()
            assert "grey area" in risk and "not approved this app" in risk and "limit or close your account" in risk, risk
            assert "25% of your Claude plan each week" in page.locator("#app").inner_text()
            assert page.locator("#cpuPct").count() == 0, "today's controls stay behind Advanced"
            page.locator('[data-act="advanced"]').click()
            assert page.locator("#reserve").is_visible() and not page.locator("#cpuPct").is_visible(), "what stays yours comes first"
            page.locator("#advmore").click()
            page.locator("#advanced").focus()
            page.evaluate("scrollTo(0, 9999)")
            low = page.evaluate("scrollY")
            page.evaluate("render()")
            assert low > 0 and page.evaluate("scrollY") == low, "a redraw must not scroll back to the last field used"
            assert page.locator("#cpuPct, #ramPct, #diskGB, #reserve, #workDir").count() == 5 and page.locator("#cpuPct").is_visible()
            page.locator('[data-act="advanced"]').click()
            start = page.locator('[data-act="startfirst"]')
            assert start.is_disabled(), "Start needs the tick"
            refused = page.evaluate("api('api/setup/finish', {}).then(() => '', e => e.message)")
            assert "notice" in refused and not page.evaluate("S.shift.active"), "the server refuses without the tick"
            fits()
            click("#consent")
            click('[data-act="startfirst"]')
            page.wait_for_function("S.shift.active && S.config.setupDone && S.config.consentAt")
            page.wait_for_function("S.projects.filter(p => p.selected && p.gameOk).length === 1", timeout=15000)
            assert page.evaluate("S.projects.find(p => p.selected).id") == second[0]
            assert len(clicks) <= 6, clicks
            assert page.evaluate("Object.values(typed).filter(Boolean).length") == 0
            assert (games / "racer.dol").read_bytes() == program
            fits()
            print(f"PASS {width}px: first open to a running shift in {len(clicks)} clicks, no typing")

            # "Add another game" goes through the same screens; an empty folder leads to the help screen.
            page.locator('[data-act="opendash"]').click()
            if width < 760:
                page.evaluate("tab = 'games'; render()")
            page.locator('[data-act="addgame"]:visible').click()
            page.wait_for_selector(".folder.sel")
            for row in page.locator(".folder.sel").all():
                row.click()
            assert page.locator('[data-act="libraryscan"]').is_disabled()
            page.locator(".folder", has_text="Downloads").click()
            page.locator('[data-act="libraryscan"]').click()
            page.wait_for_selector(".works")
            text = page.locator("#app").inner_text()
            assert "your own copy" in text and "American version" in text and "Sonic Heroes" in text
            assert page.locator('a[href="https://dolphin-emu.org/docs/guides/ripping-games/"]').count() == 1
            assert page.locator('[data-act="demo"]').count() == 1
            assert page.locator("#game-injection").count() == 0
            fits()
            page.evaluate("DQ.actions.demodone()")
            page.wait_for_function("document.querySelector('.dash')")

            # The main list holds only what runs here; everything else has a plain reason on its own page.
            page.evaluate("W.forceWizard = true; W.selected = null; go('list')")
            listed = page.locator("#app").inner_text()
            hidden = page.evaluate("S.projects.filter(p => !p.available).map(p => p.game)")
            shown = page.evaluate("[...document.querySelectorAll('.proj-t b')].map(e => e.textContent)")
            assert hidden and shown and "Mario Kart DS" in hidden and "Mario Kart DS" not in listed
            page.locator('[data-act="showlater"]').click()
            assert page.locator("h1").inner_text() == "Coming later"
            later = page.evaluate("laterProjects().map(p => p.game + p.console)")
            ready = page.evaluate("S.projects.filter(isAvailable).map(p => p.game + p.console)")
            assert later and not set(later) & set(ready), "a game that works today is not also listed as later"
            missing = page.evaluate("S.projects.filter(p => !p.available).map(p => p.game + p.console)")
            assert set(missing) - set(later) <= set(ready), "every other game is still listed"
            assert page.locator(".works li").count() == len(later)
            assert page.evaluate("S.projects.every(p => p.available !== !!p.later)")
            fits()
            page.locator('[data-act="back"]').click()
            assert page.locator("h1").inner_text() == "Games that work today"
            assert not errors, errors
            page.close()
            print(f"PASS {width}px: nothing-found help, Coming later page and Back")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()


def check_auto_usage(browser, base):
    """The paused dashboard requests a refresh, then displays the next state reading."""
    for provider, configure in [("codex", True), ("codex", False), ("claude", True), ("api", True)]:
        page = browser.new_page(service_workers="block")
        requests = []

        def state(route):
            data = route.fetch().json()
            data["config"].update(provider=provider, setupDone=True)
            data["canConfigure"] = data["canControl"] = configure
            data["shift"]["active"] = False
            data["usage"].update(weeklyPct=42 if requests else 11, resetAt=None,
                                 observedAt=datetime.now(timezone.utc).isoformat() if requests else "2020-01-01T00:00:00Z")
            route.fulfill(json=data)

        def freshen(route):
            requests.append((route.request.method, route.request.headers.get("x-sc")))
            route.fulfill(json={})

        page.route("**/api/state", state)
        page.route("**/api/usage/freshen", freshen)
        page.goto(base, wait_until="networkidle")
        page.locator(".aibox:visible").first.wait_for()
        if provider == "codex" and configure:
            page.locator(".aibox:visible").filter(has_text="42% of your week is used").first.wait_for(timeout=10000)
            assert requests == [("POST", "1")], requests
        else:
            page.evaluate("refresh()")
            assert not requests, (provider, configure, requests)
        page.close()


def check_partners(browser, base, width, height):
    page = browser.new_page(viewport={"width": width, "height": height}, service_workers="block")
    errors = []
    page.on("pageerror", lambda err: errors.append(str(err)))
    agreement = "https://github.com/yes/game/issues/1"
    checking = "https://github.com/check/game/blob/main/decompquest.json"
    picking = paused = False
    page.context.route("https://github.com/**", lambda route: route.fulfill(content_type="text/html", body="Agreement"))

    def state(route):
        data = route.fetch().json()
        common = {"available": True, "supported": True, "console": "Wii", "aiPolicy": "welcomes", "enabled": True}
        later = {**common, "available": False, "later": "Being checked before anybody's computer runs them"}
        data["projects"] = [
            {**common, "id": "local", "game": "Alpha", "repo": "local/game", "selected": True},
            {**common, "id": "fork", "game": "Zoom", "repo": "fork/game", "sha1": "shared"},
            {**common, "id": "yes", "game": "Zoom", "repo": "yes/game", "sha1": "shared", "selected": True,
             "partner": True, "partnerUrl": agreement, "aiPolicy": "assisted"},
            {**common, "id": "away", "game": "Beta", "repo": "away/game", "partner": True,
             "partnerUrl": "https://github.com/away/game/blob/main/decompquest.json"},
            {**common, "id": "bad", "game": "Abacus", "repo": "bad/game", "partner": True,
             "partnerUrl": "https://github.com/bad/game/%2e%2e/other/issues/1"},
            {**later, "id": "early", "game": "Aardvark", "repo": "early/game", "aiPolicy": "unconfirmed"},
            {**later, "id": "check", "game": "Zebra", "repo": "check/game", "partner": True, "partnerUrl": checking},
        ]
        if picking:
            for project in data["projects"]:
                project["selected"] = False
                if paused and project["id"] == "yes":
                    project.update(partner=False, partnerUrl="")
        route.fulfill(json=data)

    def follow(selector, url=agreement):
        link = page.locator(selector)
        assert link.get_attribute("href") == url and link.get_attribute("target") == "_blank"
        assert "noopener" in link.get_attribute("rel") and not link.evaluate("a => !!a.closest('button')")
        before = page.evaluate("JSON.stringify([[...(W.selected || [])], W.team])")
        with page.context.expect_page() as opened:
            link.click()
        popup = opened.value
        popup.wait_for_load_state()
        assert popup.url == url and popup.evaluate("window.opener === null")
        popup.close()
        assert page.evaluate("JSON.stringify([[...(W.selected || [])], W.team])") == before

    page.route("**/api/state", state)
    page.goto(base, wait_until="networkidle")
    page.evaluate("clearInterval(timer)")
    if width < 600:
        page.locator('[data-act="tab"][data-t="games"]').click()
    assert page.locator('.card:visible h2:has(.pill)').all_inner_texts() == ["Zoom Wii", "Alpha Wii"]
    follow(".partner a:visible")
    if width < 600:
        page.evaluate("""() => {
            S.community = {known:true};
            for (let i = 0; i < 5; i++) S.projects.unshift({...S.projects[0], id:'extra'+i, game:'Extra '+i});
            render();
        }""")
        page.locator('[data-act="tab"][data-t="community"]').click()
        games = page.locator(".m .body h2 ~ .card b:not(.mono)").all_inner_texts()
        assert len(games) == 6 and games[0] == "★ Zoom", games
        follow(".m .body a.starred")
        page.evaluate("refresh()")
    page.evaluate("""() => {
        S.projects.forEach(p => p.selected = false);
        W.forceWizard = true; step = 'matches';
        W.library = {matches:['local','fork','yes'].map(id => ({id, exact:true}))};
        W.selected = new Set(foundGroups().map(g => g.best.id)); render();
    }""")

    def ids():
        return page.locator('.proj-main').evaluate_all("rows => rows.map(row => row.dataset.id)")

    assert ids() == ["yes", "local"] and page.evaluate("[...W.selected]") == ["yes", "local"]
    follow(".proj-more a.star")
    page.locator('[data-act="showlist"]').click()
    assert ids() == ["yes", "local", "away", "bad"], "locally found games first, partners first within each group"
    assert page.locator(".proj-more a.star").count() == 2
    follow(".proj:first-child a.star")
    page.locator('[data-act="otherteams"][data-k="shared"]').click()
    page.locator('[data-act="useteam"][data-id="fork"]').click()
    page.locator('[data-act="otherteams"][data-k="shared"]').click()
    follow(".teams a.starred")
    assert page.evaluate("W.team.shared") == "fork"
    page.evaluate("W.team = {}; W.library = {}; step = 'none'; render()")
    assert page.locator(".works li b").all_inner_texts() == ["★ Beta", "★ Zoom", "Abacus", "Alpha"]
    follow(".works li:nth-child(2) a.starred")
    page.evaluate("go('later')")
    page.locator(".latergroup summary").click()
    assert "Being checked" in page.locator(".latergroup summary").inner_text()
    assert page.locator(".latergroup li b").all_inner_texts() == ["★ Zebra", "Aardvark"]
    assert "AI permission unconfirmed" in page.locator(".latergroup li").last.inner_text()
    follow(".latergroup a.starred", checking)

    page.route("**/api/projects/select", lambda route: route.fulfill(json={}))
    page.locator('[data-act="back"]').click()
    page.locator('[data-act="showlist"]').click()
    for game in ["local", "yes"]:
        page.locator(f'.proj-main[data-id="{game}"]').click()
    with page.expect_request("**/api/projects/select") as selected:
        page.locator('[data-act="savegames"]').click()
    assert selected.value.post_data_json["ids"] == ["local", "yes"]
    page.locator(".filerow").first.wait_for()
    assert page.locator(".filerow .proj-t b").all_inner_texts() == ["★ Zoom", "Alpha"]
    follow(".filerow:first-child a.starred")
    page.route("**/api/game/upload?*", lambda route: route.fulfill(json={"ok": True}))
    for method in ("picker", "drop"):
        with page.expect_request("**/api/game/upload?*") as upload, page.expect_response("**/api/state"):
            if method == "picker":
                with page.expect_file_chooser() as chooser:
                    page.locator("#drop").click()
                chooser.value.set_files({"name": "zoom.iso", "mimeType": "application/octet-stream", "buffer": b"test"})
            else:
                page.locator("#drop").evaluate("""el => {
                    const dataTransfer = new DataTransfer();
                    dataTransfer.items.add(new File(['test'], 'zoom.iso'));
                    el.dispatchEvent(new DragEvent('drop', {dataTransfer}));
                }""")
        assert parse_qs(urlsplit(upload.value.url).query)["project"] == ["yes"], method
        page.locator('.filerow:first-child [data-act="choosefile"]').wait_for()

    picking = True
    page.evaluate("""() => {
        step = 'find'; W.team = {};
        W.library = {done:true, matches:['fork','yes'].map(id => ({id, exact:true}))};
        return watchScan();
    }""")
    assert ids() == ["yes"]
    paused = True
    page.evaluate("refresh()")
    assert page.evaluate("foundGroups()[0].best.id") == "fork"
    assert ids() == ["yes"] and page.locator(".proj-main").get_attribute("aria-checked") == "true"
    assert page.locator(".proj-more a.star").count() == 0
    page.route("**/api/library/import", lambda route: route.fulfill(json={}))
    with page.expect_request("**/api/projects/select") as selected, page.expect_request("**/api/library/import") as imported:
        page.locator('[data-act="usematches"]').click()
    assert selected.value.post_data_json["ids"] == imported.value.post_data_json["ids"] == ["yes"]
    assert not errors, errors
    page.close()


def main():
    args = argparse.ArgumentParser()
    args.add_argument("--app-bin", required=True)
    args.add_argument("--part", choices=["all", "first-run", "settings"], default="all")
    opts = args.parse_args()
    with tempfile.TemporaryDirectory(prefix="decompquest-setup-") as folder:
        data = Path(folder)
        (data / "config.json").write_text(json.dumps({
            "setupDone": True, "shiftActive": True, "idleMinutes": 30,
            "workDir": str(data / "work"), "remoteMode": "off",
        }))
        port = free_port()
        base = f"http://127.0.0.1:{port}/"
        proc = subprocess.Popen([str(Path(opts.app_bin).resolve()), "--data", folder,
                                 "--port", str(port), "--no-window", "--demo"],
                                env={**os.environ, "SPARECYCLES_NO_TRAY": "1"},
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        try:
            wait_for_app(base, proc)
            with sync_playwright() as p:
                browser = p.chromium.launch()
                try:
                    if opts.part != "first-run":
                        check_auto_usage(browser, base)
                    for width, height in [(1440, 900), (390, 844)] if opts.part != "settings" else []:
                        check_first_run(browser, opts.app_bin, width, height)
                        check_partners(browser, base, width, height)
                    for width, height in [(900, 820), (390, 844)] if opts.part != "first-run" else []:
                        page = browser.new_page(viewport={"width": width, "height": height})
                        errors = []
                        page.on("pageerror", lambda err: errors.append(str(err)))
                        page.goto(base, wait_until="networkidle")
                        initial = page.evaluate("S.config")
                        assert initial["idleMinutes"] == 0
                        assert not initial["shiftActive"], "Opening the app must leave shifts paused"
                        # Rendering fixtures expose experimental support and policy uncertainty
                        # without depending on the live catalogue or this test host's architecture.
                        page.evaluate("W.selected = new Set()")
                        adapter_row = page.evaluate("projRow({id:'review-fixture',repo:'owner/project',game:'Synthetic console',template:'n64-gex',supported:true,aiPolicy:'assisted',supportNote:'Clean whole-game check required',progressPct:0}, (W.open = 'fixture', {key:'fixture', teams:[]}))")
                        page.evaluate("W.open = null")
                        assert 'Still being tested' in adapter_row and 'may not work on every computer' in adapter_row and 'Clean whole-game check required' in adapter_row
                        unknown_row = page.evaluate("projRow({id:'policy-fixture',repo:'owner/project',game:'Synthetic policy',supported:false,aiPolicy:'unconfirmed',progressPct:0})")
                        later_row = page.evaluate("laterRow({id:'policy-fixture',repo:'owner/project',game:'Synthetic policy',supported:false,aiPolicy:'unconfirmed'})")
                        assert 'AI permission unconfirmed' in later_row
                        assert 'AI permission unconfirmed' in unknown_row and 'AI-assisted' not in unknown_row
                        if width == 900:
                            # An existing install is asked once, by its own Start button.
                            refused = page.evaluate("api('api/shift', {action:'start'}).then(() => '', e => e.message)")
                            assert "notice" in refused and not page.evaluate("S.shift.active")
                            page.locator('[data-act="start"]:visible').click()
                            go = page.locator('[data-act="consentstart"]')
                            assert go.is_disabled()
                            page.locator("#consent").click()
                            go.click()
                            page.wait_for_function("S.shift.active && S.config.consentAt")
                            page.evaluate("async () => { await api('api/shift', {action:'stop'}); await refresh(); }")
                        page.locator('[data-act="start"]:visible').click()
                        page.wait_for_function("S.shift.active")
                        assert page.evaluate("S.shift.active")
                        page.evaluate("async () => { await api('api/config', {shiftActive:false, idleMinutes:30}); await refresh(); }")
                        assert page.evaluate("S.shift.active && S.config.idleMinutes === 0")
                        page.evaluate("async () => { await api('api/shift', {action:'stop'}); await refresh(); }")
                        assert not page.evaluate("S.shift.active")
                        page.evaluate("W.forceWizard = true; W.selected = new Set(); step = 'list'; render()")
                        nav = page.locator('[data-act="savegames"]')
                        assert nav.is_disabled(), "Continue must require a selection"
                        page.locator('[data-act="toggleproj"]').first.click()
                        assert nav.is_enabled()
                        for fraction in [0, 0.5, 1]:
                            page.evaluate("f => window.scrollTo(0, (document.body.scrollHeight-innerHeight)*f)", fraction)
                            box = nav.bounding_box()
                            assert box and 0 <= box["x"] and box["x"] + box["width"] <= width
                            assert 0 <= box["y"] and box["y"] + box["height"] <= height, "Continue is off screen"
                        page.locator('[data-act="toggleproj"]').first.click()
                        assert nav.is_disabled(), "Removing last selection must disable Continue"
                        page.locator('[data-act="toggleproj"]').first.click()
                        nav.click()
                        page.wait_for_selector("#file", state="attached")
                        assert page.locator("h1").inner_text() == "Add your copy of the games"
                        # Fast typing: a redraw used to put the previous letters back ("zelda" became "zzla").
                        page.evaluate("go('list')")
                        page.locator("#search").press_sequentially("zelda", delay=5)
                        assert page.locator("#search").input_value() == "zelda"
                        assert page.evaluate("W.search") == "zelda"
                        page.evaluate("W.search = ''; delete typed.search; go('files')")
                        print(f"PASS {width}px: Continue enabled on selection and reachable at top/middle/bottom")
                        library = data / f"library-{width}"
                        library.mkdir()
                        (library / "synthetic.dol").write_bytes(b"not a real game")
                        page.evaluate("go('find')")
                        page.wait_for_function("W.folders")
                        page.locator('[data-act="typepath"]').click()
                        page.locator('#library-path').fill('zelda')
                        page.locator('[data-act="addpath"]').click()
                        assert 'Type the whole path' in page.locator('#app').inner_text() and not page.evaluate("W.folders.some(f => f.path === 'zelda')")
                        page.locator('#library-path').fill(str(library))
                        page.wait_for_timeout(3300)
                        assert page.locator('#library-path').input_value() == str(library), 'typed path must survive refreshes'
                        page.locator('[data-act="addpath"]').click()
                        page.wait_for_function("W.folders[0].source === 'chosen'")
                        page.evaluate("W.folders.forEach((f, i) => { f.on = i === 0; }); render()")
                        page.locator('[data-act="libraryscan"]').click()
                        page.wait_for_function("W.library && !W.library.running && W.library.checked === 1", timeout=15000)
                        assert page.evaluate("W.library.matched") == 0
                        page.wait_for_selector('.works')
                        assert '1 file checked' in page.locator('#app').inner_text()
                        assert (library / 'synthetic.dol').read_bytes() == b'not a real game'
                        assert page.evaluate("W.library.problems.length > 0")
                        assert page.evaluate("W.library.problems[0].file") == 'synthetic.dol'
                        page.evaluate("go('files')")
                        assert page.locator('#file').get_attribute('accept') is None, 'Serial-named PS2 files must not be hidden by extension filters'
                        assert 'RAR' in page.locator('#drop').inner_text()
                        assert '.z64/.v64/.n64' in page.locator('#drop').inner_text()
                        print(f"PASS {width}px: real folder scan rejects wrong game and preserves original")

                        # Explicit transport fixture: browser upload progress is not disc-verification progress.
                        page.evaluate("""() => {
                            window.RealXHR = XMLHttpRequest;
                            window.XMLHttpRequest = class {
                                constructor() { this.upload = {}; window.testXHR = this; }
                                open() {} setRequestHeader() {} send() {}
                            };
                        }""")
                        page.locator("#file").set_input_files({"name": "fixture.dol", "mimeType": "application/octet-stream", "buffer": b"synthetic test"})
                        page.evaluate("testXHR.upload.onprogress({lengthComputable:true, loaded:100, total:100})")
                        assert "Copying file… 99%" in page.locator("#app").inner_text()
                        assert "100%" not in page.locator("#app").inner_text()
                        page.evaluate("testXHR.upload.onload()")
                        page.wait_for_timeout(3300)  # exercises the real periodic state refresh/render
                        assert "Checking disc…" in page.locator("#app").inner_text()
                        assert "No result is known yet" in page.locator("#app").inner_text()
                        assert "100%" not in page.locator("#app").inner_text()
                        page.evaluate("""async () => {
                            testXHR.responseText = JSON.stringify({ok:false, title:'Wrong version', message:'Test mismatch; choose the required revision.'});
                            await testXHR.onload();
                            window.XMLHttpRequest = RealXHR;
                        }""")
                        assert "Wrong version" in page.locator("#app").inner_text()
                        assert "Checking disc…" not in page.locator("#app").inner_text()
                        # Render a verified success state separately from the rejection path.
                        page.evaluate("""() => {
                            const game = S.projects.find(p => p.selected);
                            game.gameOk = true; W.games[game.id] = {busy:false}; render();
                        }""")
                        assert "Correct version" in page.locator("#app").inner_text()
                        page.evaluate("S.projects.find(p => p.selected).gameOk = false; render()")
                        # Exercise the actual upload/check endpoint with a synthetic, invalid DOL.
                        page.locator("#file").set_input_files({"name": "invalid.dol", "mimeType": "application/octet-stream", "buffer": b"not a real game"})
                        page.wait_for_function("Object.values(W.games).every(g => !g.busy) && Object.values(W.games).some(g => g.name === 'invalid.dol')")
                        page.locator(".game-error").wait_for(state="visible")
                        assert page.locator(".game-error").is_visible()
                        assert "Correct version" not in page.locator("#app").inner_text()
                        assert "100%" not in page.locator("#app").inner_text()
                        print(f"PASS {width}px: transfer/check stages and real invalid-file rejection")
                        page.evaluate("W.forceWizard = false; modal = settingsModal; render()")
                        assert not page.locator("#s_cpuPct").is_visible(), "technical settings start folded away"
                        page.locator("#moresettings").click()
                        work_folder = page.get_by_label("Work folder", exact=True)
                        assert work_folder.count() == 1, "Settings must show the work folder chosen during setup"
                        assert work_folder.input_value() == str(data / "work")
                        assert work_folder.get_attribute("readonly") is not None
                        assert work_folder.evaluate("e => getComputedStyle(e).color === getComputedStyle(document.body).color")
                        work_folder.scroll_into_view_if_needed()
                        work_folder.select_text()
                        assert work_folder.evaluate("e => e.selectionEnd - e.selectionStart") == len(str(data / "work"))
                        box = work_folder.bounding_box()
                        assert box and 0 <= box["x"] and box["x"] + box["width"] <= width
                        assert "computer running DecompQuest" in page.locator(".modal").inner_text()
                        assert "inside the container" in page.locator(".modal").inner_text()
                        # Rendering-only fixture: long Windows/network-style paths stay intact,
                        # and path characters cannot create markup. Never save this fake path.
                        long_path = "C:\\Game work\\" + "long folder name\\" * 20 + "</textarea><img id=path-injection>"
                        page.evaluate("path => { S.config.workDir = path; render(); }", long_path)
                        assert work_folder.input_value() == long_path
                        assert page.locator("#path-injection").count() == 0
                        assert work_folder.evaluate("e => e.scrollWidth <= e.clientWidth + 1")
                        page.evaluate("async () => { await refresh(); }")
                        assert work_folder.input_value() == str(data / "work")
                        assert page.locator('[data-act="checkupdate"]').count() == 1
                        assert page.locator("#s_idleMinutes").count() == 0
                        assert "Only when you press Start" in page.locator(".modal").inner_text()
                        page.locator("#s_timeFormat").select_option("12h")
                        page.wait_for_timeout(3300)
                        assert page.locator("#s_timeFormat").input_value() == "12h"
                        page.evaluate("window.pops = 0; addEventListener('popstate', () => pops++)")
                        page.locator('[data-act="savesettings"]').click()
                        page.wait_for_function("S.config.timeFormat === '12h'")
                        page.wait_for_timeout(200)
                        assert page.evaluate("pops") == 0, "closing a pop-up must not press the browser's Back: it cancels a reload"
                        page.reload(wait_until="networkidle")
                        assert page.evaluate("S.config.timeFormat") == "12h"
                        assert page.evaluate("S.config.workDir") == str(data / "work")
                        assert json.loads((data / "config.json").read_text())["workDir"] == str(data / "work")
                        print(f"PASS {width}px: Settings shows selectable work folder; saving other settings preserves its path")
                        assert page.evaluate("formatClock(new Date(2026, 0, 1, 23, 10))") == "11:10 PM"
                        page.evaluate("async () => { await setCfg({timeFormat:'24h'}); }")
                        assert page.evaluate("formatClock(new Date(2026, 0, 1, 23, 10))") == "23:10"
                        assert page.evaluate("formatClock(new Date(2026, 0, 1, 0, 0))") == "00:00"
                        page.evaluate("async () => { await setCfg({timeFormat:'bad'}); }")
                        assert page.evaluate("S.config.timeFormat") == "24h"
                        assert page.evaluate("sortedProjects([{id:'a',game:'A'},{id:'b',game:'B',lastActivity:'2026-01-01T00:00:00Z'},{id:'c',game:'C',lastActivity:'2026-02-01T00:00:00Z'}]).map(p=>p.id)") == ['c','b','a']
                        assert page.evaluate("activityLabel({lastActivity:'invalid'})") == 'last worked on: not known'
                        assert page.evaluate("copyETA({etaSeconds:20,progressAt:Date.now()})") == 'About 20s remaining'
                        assert page.evaluate("copyETA({etaSeconds:20,progressAt:Date.now()-11000})") == 'Estimating time remaining…'
                        print(f"PASS {width}px: time format survives refresh/save, midnight, activity ordering and ETA expiry")
                        page.evaluate("W.moreSettings = true; modal = settingsModal; render()")
                        page.locator('#s_aiModel').select_option('sonnet')
                        page.wait_for_timeout(3300)
                        assert page.locator('#s_aiModel').input_value() == 'sonnet'
                        page.locator('[data-act="savesettings"]').click()
                        page.wait_for_function("S.config.claudeModel === 'sonnet'")
                        page.reload(wait_until='networkidle')
                        assert page.evaluate('S.config.claudeModel') == 'sonnet'
                        page.evaluate("async () => { await setCfg({provider:'codex', codexModel:'gpt-6.2-sol'}); }")
                        page.evaluate("W.moreSettings = true; modal = settingsModal; render()")
                        assert page.locator('#s_aiModel').input_value() == 'gpt-6.2-sol'
                        # Read-only provider payload fixture: never query the tester's actual account.
                        page.route('**/api/usage/refresh', lambda route: route.fulfill(json={
                            'provider':'codex', 'observedAt':'2026-01-01T00:00:00Z', 'weeklyPercent':16,
                            'windows':[{'bucket':'codex','window':'secondary','usedPercent':16,'windowDurationMins':10080,'resetsAt':0}],
                        }))
                        page.locator('[data-act="refreshquota"]').click()
                        page.wait_for_function('W.quota && !W.quotaBusy')
                        assert '84% remaining' in page.locator('.modal').inner_text()
                        page.unroute('**/api/usage/refresh')
                        page.locator('#s_aiModel').select_option('auto')
                        page.locator('[data-act="savesettings"]').click()
                        page.wait_for_function("S.config.codexModel === 'auto'")
                        rejected = page.evaluate("async () => { try { await api('api/config',{claudeModel:'--help'}); return false; } catch(e) { return true; } }")
                        assert rejected
                        assert '>Later<' in page.evaluate("statusPill({status:'tricky', attempts:2, updated:new Date().toISOString(), note:'The AI did not change anything'})")
                        assert 'Not solved yet' in page.evaluate("statusPill({status:'tricky', attempts:20, updated:new Date(Date.now()-7*3600000).toISOString(), note:'No match'})")
                        retry_note = page.evaluate("pieceNote({status:'tricky', attempts:3, startMatch:99.5, match:99.6, gainPct:0.01, note:'Not finished'}, 'Game')")
                        assert 'It was at 99.50% before your AI began' in retry_note and 'Tried 3 times' in retry_note and 'of 2' not in retry_note and 'another turn later' in retry_note
                        assert 'Not solved yet' in page.evaluate("statusPill({status:'tricky', attempts:1})")
                        assert '>Later<' not in page.evaluate("statusPill({status:'tricky', attempts:3, improved:true, updated:new Date().toISOString()})")
                        assert '>Later<' not in page.evaluate("statusPill({status:'tricky', attempts:3, retryRequested:true, updated:new Date().toISOString()})")
                        eta = page.evaluate("""() => {
                            const oldLive = S.live, oldShift = S.shift;
                            S.shift = {...oldShift, active:true};
                            S.live = {mode:'setup',buildStage:'ninja',buildStarted:new Date(Date.now()-10000).toISOString(),buildEstimate:60};
                            const result = liveInfo().sub;
                            S.live = oldLive; S.shift = oldShift; return result;
                        }""")
                        assert 'About 50 seconds to go' in eta or 'About 49 seconds to go' in eta, eta
                        assert 'going by last time' in eta
                        # Two workers on one game: the title counts both, and a retried old piece is not hidden by history.
                        title, first = page.evaluate("""() => {
                            const old = [S.live, S.shift, S.pieces];
                            const piece = (id, status) => ({id, status, title:id, function:id, match:0, gainPct:0, attempts:1, project:'', updated:new Date().toISOString()});
                            S.shift = {...S.shift, active:true};
                            S.live = {mode:'working', pieceId:'new', project:''};
                            S.pieces = [piece('new','working'), ...Array.from({length:20}, (_, i) => piece('past' + i,'sent')), piece('retried','working')];
                            const result = [liveInfo().title, workFirst().slice(0, 3).map(p => p.id).join()];
                            [S.live, S.shift, S.pieces] = old; return result;
                        }""")
                        assert title == 'Working on 2 pieces' and first == 'new,retried,past0', (title, first)
                        assert 'Interrupted' in page.evaluate("statusPill({status:'tricky', note:'Paused before it finished'})")
                        page.evaluate("S.usage.weeklyPct = 16; S.usage.observedAt = new Date().toISOString(); render()")
                        assert '16% of your week is used' in page.locator('#app').inner_text()
                        assert 'Leftover used for games' not in page.locator('#app').inner_text()
                        page.evaluate("S.usage.observedAt = new Date(Date.now() - 3 * 864e5).toISOString(); render()")
                        assert 'was used when last checked, 3 days ago' in page.locator('#app').inner_text()
                        page.evaluate("S.usage.resetAt = new Date(Date.now() - 864e5).toISOString(); render()")
                        assert 'shows here after the next piece' in page.locator('#app').inner_text()
                        assert page.evaluate("getComputedStyle(document.documentElement).colorScheme") == 'dark'
                        assert 'Leftover used for games' not in page.locator('#app').inner_text()
                        # What the pages say has to agree with what is going on.
                        said = page.evaluate("""() => {
                            const old = [S.live, S.shift]; const piece = {status:'working', project:''};
                            S.shift = {...old[1], active:false}; const paused = statusPill(piece);
                            S.shift = {...old[1], active:true}; S.projects.forEach(p => { p.enabled = p.selected; }); const on = statusPill(piece);
                            S.live = {mode:'off', reason:'Paused by you'}; const fresh = liveInfo();
                            [S.live, S.shift] = old; return [paused, on, fresh.title, fresh.label];
                        }""")
                        assert 'Paused' in said[0] and 'Working' in said[1], said
                        assert said[2:] == ['Getting started', 'On'], "an old pause reason must not follow a new start"
                        stopped = page.evaluate("""() => {
                            const old = [S.live, S.shift, S.projects];
                            S.shift = {...old[1], active:true}; S.live = {mode:'off'};
                            S.projects = old[2].map(p => ({...p, enabled:false})); const title = liveInfo().title;
                            [S.live, S.shift, S.projects] = old; return title;
                        }""")
                        assert stopped in ('Your game is paused', 'Your games are paused', 'No game yet'), stopped
                        words = page.evaluate("""() => {
                            typed.s_paceWeek = '1'; const spread = paceWords(); typed.s_paceWeek = '0'; const soon = paceWords();
                            delete typed.s_paceWeek; return [spread, soon];
                        }""")
                        assert words[0] != words[1] and 'until your limit' in words[1], "the explanation follows the picked choice"
                        # With its only game switched off, the main button offers the thing that helps.
                        button = page.evaluate("""() => {
                            const old = [S.shift, S.projects, W.forceWizard]; W.forceWizard = false;
                            S.shift = {...old[0], active:true}; S.projects = old[1].map((p, i) => ({...p, selected:i === 0, enabled:false}));
                            const box = document.createElement('div'); box.innerHTML = dashboard();
                            [S.shift, S.projects, W.forceWizard] = old; const b = box.querySelector('.hero .btn'); return [b.dataset.act, b.textContent.slice(0, 5)];
                        }""")
                        assert button == ['gametoggle', 'Start'], button
                        # Settings: keyboard stays inside, Escape closes, nothing runs off the edge.
                        page.locator('[data-act="settings"]:visible').click()
                        page.evaluate("W.moreSettings = false; render()")
                        for more in (False, True):
                            if more: page.locator('#moresettings').click()
                            over = page.evaluate("[...document.querySelectorAll('.modal *')].filter(e => e.getClientRects().length && e.getBoundingClientRect().right > document.querySelector('.modal').getBoundingClientRect().right + 1).map(e => e.outerHTML.slice(0, 90))")
                            assert not over, over
                        page.evaluate("document.querySelector('.modal').scrollTop = 300")
                        low = page.evaluate("document.querySelector('.modal').scrollTop")
                        page.evaluate("render()")
                        assert low > 0 and page.evaluate("document.querySelector('.modal').scrollTop") == low, "a redraw must not jump Settings to the top"
                        page.go_back()
                        page.wait_for_function("!modal")
                        page.locator('[data-act="settings"]:visible').click()
                        for _ in range(45):
                            page.keyboard.press('Tab')
                            assert page.evaluate("!!document.activeElement.closest('.modal')"), "Tab must stay in Settings"
                        page.keyboard.press('Escape')
                        assert page.locator('.modal').count() == 0, "Escape closes Settings"
                        # The AI can be changed after setup, and Back leaves everything as it was.
                        page.evaluate("async () => { await setCfg({provider:'claude'}); }")
                        signed_out = {'claude': {'installed': True, 'loggedIn': True}, 'codex': {'installed': True, 'loggedIn': False}, 'install': {}, 'login': {}}
                        page.route('**/api/provider', lambda route: route.fulfill(json=signed_out))  # whatever this computer is signed in to
                        page.locator('[data-act="settings"]:visible').click()
                        page.locator('[data-act="changeai"]').click()
                        page.wait_for_selector('.wiz-ai')
                        page.route('**/api/provider/*', lambda route: route.fulfill(json={'ok': True}))  # never install or sign in here
                        page.locator('.prov[data-p="codex"]').click()
                        page.wait_for_function("S.config.provider === 'codex'")
                        page.locator('[data-act="back"]').click()
                        page.wait_for_selector('.dash', state='attached')
                        page.wait_for_function("!W.forceWizard && !W.aiOnly && S.config.provider === 'claude'")  # not signed in to ChatGPT: keep the AI that worked
                        # Looking at the key form and leaving without a key changes nothing either.
                        page.evaluate("wizardActions.changeai()")
                        page.locator('.prov[data-p="api"]').click()
                        page.wait_for_selector('#apiKey')
                        assert page.evaluate("S.config.provider") == 'claude' and page.locator('[data-act="next"]').is_disabled()
                        page.locator('[data-act="endwiz"]').click()
                        page.wait_for_selector('.dash', state='attached')
                        assert page.evaluate("S.config.provider") == 'claude'
                        # A real change is said on the main screen, and the full Claude warning is there before switching to it.
                        page.evaluate("async () => { await setCfg({provider:'codex'}); W.savedConsent = S.config.consentAt; S.config.consentAt = '2026-12-20T10:00:00Z'; wizardActions.changeai(); }")
                        page.wait_for_selector('.provs .risk')
                        assert 'limit or close your account' in page.locator('.provs .risk').inner_text()
                        page.locator('.prov[data-p="claude"]').click()
                        page.locator('.ainote:visible').wait_for()
                        assert 'now uses Claude' in page.locator('.ainote:visible').inner_text()
                        page.unroute('**/api/provider/*')
                        page.unroute('**/api/provider')
                        # Every service has its own model names, so changing the service changes the model.
                        page.evaluate("async () => { await setCfg({provider:'api', apiVendor:'openrouter', apiModel:'anthropic/claude-sonnet-5.6'}); W.forceWizard = true; go('ai'); }")
                        page.locator('#apiVendor').select_option('anthropic')
                        page.wait_for_function("S.config.apiVendor === 'anthropic' && S.config.apiModel === 'claude-sonnet-5-6'")
                        page.locator('#apiKey').press_sequentially('made-up-key', delay=5)
                        assert page.locator('[data-act="next"]').is_enabled(), "the button wakes up while the key is typed"
                        assert page.locator('#apiKey').input_value() == 'made-up-key'
                        page.wait_for_timeout(3300)  # a periodic redraw must not save a key that is still being typed
                        assert not page.evaluate('S.config.apiKey') and page.locator('#apiKey').input_value() == 'made-up-key'
                        page.evaluate("async () => { delete typed.apiKey; W.forceWizard = false; await setCfg({provider:'claude', claudeModel:'auto'}); }")
                        print(f"PASS {width}px: model settings, invalid-name rejection, clear outcomes and account quota labels")
                        assert not errors, errors
                        page.close()
                finally:
                    browser.close()
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()


if __name__ == "__main__":
    main()
