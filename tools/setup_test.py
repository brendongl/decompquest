#!/usr/bin/env python3
"""Real embedded UI regression checks; fake only XHR timing for slow-disc states.

Runs the app in demo mode with fresh storage: no AI, game files or credentials.
"""
import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile

from playwright.sync_api import sync_playwright
from pwa_test import free_port, wait_for_app


def main():
    args = argparse.ArgumentParser()
    args.add_argument("--app-bin", required=True)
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
                    for width, height in [(900, 820), (390, 844)]:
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
                        adapter_row = page.evaluate("projRow({id:'review-fixture',repo:'owner/project',game:'Synthetic console',template:'n64-gex',supported:true,aiPolicy:'assisted',supportNote:'Clean whole-game check required',progressPct:0})")
                        assert 'Experimental adapter' in adapter_row and 'Clean whole-game check required' in adapter_row
                        unknown_row = page.evaluate("projRow({id:'policy-fixture',repo:'owner/project',game:'Synthetic policy',supported:false,aiPolicy:'unconfirmed',progressPct:0})")
                        assert 'AI permission unconfirmed' in unknown_row and 'AI-assisted' not in unknown_row
                        page.evaluate("async () => { await api('api/shift', {action:'start'}); await refresh(); }")
                        assert page.evaluate("S.shift.active")
                        page.evaluate("async () => { await api('api/config', {shiftActive:false, idleMinutes:30}); await refresh(); }")
                        assert page.evaluate("S.shift.active && S.config.idleMinutes === 0")
                        page.evaluate("async () => { await api('api/shift', {action:'stop'}); await refresh(); }")
                        assert not page.evaluate("S.shift.active")
                        page.evaluate("W.forceWizard = true; W.selected = new Set(); step = 4; render()")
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
                        print(f"PASS {width}px: Continue enabled on selection and reachable at top/middle/bottom")
                        library = data / f"library-{width}"
                        library.mkdir()
                        (library / "synthetic.dol").write_bytes(b"not a real game")
                        page.locator('#library-path').fill(str(library))
                        page.locator('[data-act="libraryscan"]').click()
                        page.wait_for_function("W.library && !W.library.running && W.library.checked === 1", timeout=15000)
                        assert page.evaluate("W.library.matched") == 0
                        assert 'Scan finished' in page.locator('#app').inner_text()
                        assert (library / 'synthetic.dol').read_bytes() == b'not a real game'
                        assert page.evaluate("W.library.problems.length > 0")
                        page.locator('summary', has_text='Recent files that did not match').click()
                        assert 'synthetic.dol' in page.locator('details').inner_text()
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
                        page.locator('[data-act="savesettings"]').click()
                        page.wait_for_function("S.config.timeFormat === '12h'")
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
                        assert page.evaluate("activityLabel({lastActivity:'invalid'})") == 'Last code push: not known'
                        assert page.evaluate("copyETA({etaSeconds:20,progressAt:Date.now()})") == 'About 20s remaining'
                        assert page.evaluate("copyETA({etaSeconds:20,progressAt:Date.now()-11000})") == 'Estimating time remaining…'
                        print(f"PASS {width}px: time format survives refresh/save, midnight, activity ordering and ETA expiry")
                        page.evaluate("modal = settingsModal; render()")
                        page.locator('#s_aiModel').select_option('sonnet')
                        page.wait_for_timeout(3300)
                        assert page.locator('#s_aiModel').input_value() == 'sonnet'
                        page.locator('[data-act="savesettings"]').click()
                        page.wait_for_function("S.config.claudeModel === 'sonnet'")
                        page.reload(wait_until='networkidle')
                        assert page.evaluate('S.config.claudeModel') == 'sonnet'
                        page.evaluate("async () => { await setCfg({provider:'codex', codexModel:'gpt-6.2-sol'}); }")
                        page.evaluate("modal = settingsModal; render()")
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
                        assert 'Resting · will revisit' in page.evaluate("statusPill({status:'tricky', attempts:2, updated:new Date().toISOString(), note:'The AI did not change anything'})")
                        assert 'No match yet' in page.evaluate("statusPill({status:'tricky', attempts:20, updated:new Date(Date.now()-7*3600000).toISOString(), note:'No match'})")
                        retry_note = page.evaluate("pieceNote({status:'tricky', attempts:3, startMatch:99.5, match:99.6, gainPct:0.01, note:'Not finished'}, 'Game')")
                        assert 'Started at 99.50% before our work' in retry_note and 'of 2' not in retry_note and 'six hours' in retry_note
                        assert 'No match yet' in page.evaluate("statusPill({status:'tricky', attempts:1})")
                        assert 'Resting' not in page.evaluate("statusPill({status:'tricky', attempts:3, improved:true, updated:new Date().toISOString()})")
                        assert 'Resting' not in page.evaluate("statusPill({status:'tricky', attempts:3, retryRequested:true, updated:new Date().toISOString()})")
                        eta = page.evaluate("""() => {
                            const oldLive = S.live, oldShift = S.shift;
                            S.shift = {...oldShift, active:true};
                            S.live = {mode:'setup',buildStage:'ninja',buildStarted:new Date(Date.now()-10000).toISOString(),buildEstimate:60};
                            const result = liveInfo().sub;
                            S.live = oldLive; S.shift = oldShift; return result;
                        }""")
                        assert 'remaining for this stage' in eta and 'previous successful run' in eta
                        assert 'Attempt interrupted' in page.evaluate("statusPill({status:'tricky', note:'Paused before it finished'})")
                        page.evaluate("S.usage.weeklyPct = 16; S.usage.observedAt = new Date().toISOString(); render()")
                        assert '84% · last reported' in page.locator('#app').inner_text()
                        assert 'Leftover used for games' not in page.locator('#app').inner_text()
                        page.evaluate("async () => { await setCfg({provider:'claude', claudeModel:'auto'}); }")
                        print(f"PASS {width}px: model settings, invalid-name rejection, clear outcomes and account quota labels")
                        # Supply only the project type. Save, refresh and storage use the real app.
                        def selected_save(route):
                            response = route.fetch()
                            state = response.json()
                            next(game for game in state["projects"] if game["selected"])["template"] = "decompdecomp"
                            route.fulfill(response=response, json=state)

                        page.route("**/api/state", selected_save)
                        page.reload(wait_until="networkidle")
                        settings = page.locator('[data-act="settings"]:visible')
                        settings.click()
                        workers = page.get_by_label("Workers", exact=True)
                        save = page.locator('[data-act="savesettings"]')
                        previous = page.evaluate("S.config.workers")
                        page.evaluate("""() => {
                            window.invalidWorkers = [];
                            document.addEventListener('invalid', e => {
                                if (e.target.id === 's_workers') invalidWorkers.push(e.target.value);
                            }, true);
                        }""")
                        for invalid in ["0", "1.5", "17", ""]:
                            workers.fill(invalid)
                            save.click()
                            assert workers.is_visible() and not workers.evaluate("e => e.validity.valid")
                        assert page.evaluate("invalidWorkers") == ["0", "1.5", "17", ""]
                        assert json.loads((data / "config.json").read_text())["workers"] == previous
                        count = 16 if previous != 16 else 3
                        workers.fill(str(count))
                        with page.expect_response("**/api/config") as saved:
                            save.click()
                        assert saved.value.ok and saved.value.request.post_data_json["workers"] == count
                        workers.wait_for(state="detached")
                        page.reload(wait_until="networkidle")
                        assert page.evaluate("S.config.workers") == count
                        assert json.loads((data / "config.json").read_text())["workers"] == count
                        settings.click()
                        assert workers.input_value() == str(count)
                        page.locator('button[data-act="closemodal"]').click()
                        page.unroute("**/api/state", selected_save)
                        print(f"PASS {width}px: Workers rejects invalid input and survives Save and reload")
                        # Synthetic active pieces exercise both layouts without starting an AI session.
                        result = page.evaluate("""() => {
                            const saved = S, root = document.createElement('div');
                            const pieces = Array.from({length:16}, (_, i) => ({
                                id:String(i), title:'Piece '+i, function:'fn_'+i, status:'working', match:0, gainPct:0
                            }));
                            const workers = pieces.map(p => ({pieceId:p.id, mode:'working', log:['<test>'+p.id]}));
                            workers[0].mode = 'verifying';
                            S = {...S, shift:{active:true}, pieces:pieces.slice().reverse(),
                                 live:{mode:'working', reason:'Working on 16 functions', workers, pieceId:'0'},
                                 projects:[{selected:true, template:'dtk'}]};
                            const hidden = !settingsModal().includes('id="s_workers"');
                            S.projects[0].template = 'decompdecomp';
                            root.innerHTML = settingsModal();
                            const input = root.querySelector('#s_workers');
                            const bounds = [0, 1, 1.5, 16, 17].map(n => { input.value = n; return input.validity.valid; });
                            root.innerHTML = dashboard();
                            const cards = root.querySelectorAll(innerWidth > 760 ? '.d .loglines' : '.m .loglines');
                            const functions = Array.from(cards, log => log.closest('.card').querySelector('.mono').textContent);
                            const paired = Array.from(cards).every(log => {
                                const card = log.closest('.card'), id = log.textContent.slice(6);
                                return !log.children.length && card.querySelector('.mono').textContent === 'fn_'+id
                                    && (id !== '0' || card.textContent.includes('Verifying'));
                            });
                            S.live.poolLog = ['Stopping: <test>'];
                            root.innerHTML = dashboard();
                            const shared = root.querySelector(innerWidth > 760 ? '.d .loglines' : '.m .loglines');
                            const escaped = !shared.children.length && shared.textContent === 'Stopping: <test>';
                            S.live.workers = workers.slice(0, 1);
                            const single = liveInfo().title;
                            S = saved;
                            return {hidden, bounds, paired, count:cards.length, functions:functions.sort(), single, escaped};
                        }""")
                        assert result == dict(hidden=True, bounds=[False, True, False, True, False],
                                              functions=sorted(f"fn_{i}" for i in range(16)),
                                              paired=True, count=16, single="Piece 0", escaped=True), result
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
