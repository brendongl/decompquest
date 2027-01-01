#!/usr/bin/env python3
"""Drive the real app the way a new Windows user would, and check what happened.

Installs from a fake Downloads folder into this account's real profile, so run it only on a throwaway
machine. `--no-install` runs just the build-and-check part in a private folder (works on Linux too).
The AI is a stand-in with prepared answers (tools/windows_fixture/stubai); everything else is real.
"""
import argparse
import ctypes
import hashlib
import http.server
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
FIXTURE = ROOT / "tools" / "windows_fixture"
TEMPLATE_COMMIT = "8a90f3c7cb73cf48f0f7a709e5e20437fc39e65d"  # encounter/dtk-template, CC0-1.0
WINDOWS = os.name == "nt"
EXE = ".exe" if WINDOWS else ""
PROJECT = "dq-fixture"
results = []


def passed(text):
    results.append(text)
    print("PASS", text, flush=True)


def need(ok, text, detail=""):
    if not ok:
        raise AssertionError(f"{text}\n{detail}")
    passed(text)


def wait(what, check, seconds, step=0.5):
    deadline = time.monotonic() + seconds
    last = None
    while time.monotonic() < deadline:
        try:
            last = check()
            if last:
                return last
        except (OSError, ValueError) as exc:
            last = exc
        time.sleep(step)
    raise AssertionError(f"timed out after {seconds}s waiting for {what}; last: {last!r}")


class App:
    def __init__(self, port):
        self.base = f"http://127.0.0.1:{port}/"

    def get(self, path):
        with urllib.request.urlopen(self.base + path, timeout=30) as r:
            return json.load(r)

    def post(self, path, body):
        data = body if isinstance(body, bytes) else json.dumps(body).encode()
        req = urllib.request.Request(self.base + path, data=data, headers={"X-SC": "1"})
        try:
            with urllib.request.urlopen(req, timeout=300) as r:
                return json.load(r)
        except urllib.error.HTTPError as exc:
            raise AssertionError(f"{path}: {exc.code} {exc.read().decode(errors='replace')}") from exc


def game():
    return bytes.fromhex("".join((FIXTURE / "game.hex").read_text().split()))


def serve_registry():
    """The game list normally comes from GitHub; this build reads it from here so it lists the test game."""
    entry = {"id": PROJECT, "game": "Score Counter (test program)", "console": "GameCube", "region": "test",
             "repo": "encounter/dtk-template", "branch": TEMPLATE_COMMIT, "pin": TEMPLATE_COMMIT, "version": "DQTEST", "emoji": "🧪",
             "color": "#2980b9", "aiPolicy": "assisted", "progressPct": 0, "template": "dtk", "supported": True,
             "report": "build/DQTEST/report.json", "origDir": "orig/DQTEST", "dolPath": "orig/DQTEST/sys/main.dol",
             "sha1": hashlib.sha1(game()).hexdigest(), "rules": "README.md", "finished": False}
    body = json.dumps([entry]).encode()

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            pass

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return f"http://127.0.0.1:{server.server_port}/projects.json"


def go_build(out, package, ldflags=""):
    subprocess.run(["go", "build", "-buildvcs=false", "-trimpath", "-ldflags", ldflags, "-o", str(out), package],
                   cwd=ROOT, check=True)


def powershell(script):
    env = {k: v for k, v in os.environ.items() if k.upper() != "PSMODULEPATH"}  # the runner's shell is PowerShell 7
    out = subprocess.run(["powershell", "-NoProfile", "-Command", script], capture_output=True, text=True, env=env)
    if out.returncode:
        raise AssertionError(f"PowerShell: {script[:200]}\n{out.stderr[-1500:]}")
    return out.stdout.strip()


class ConsoleWatch(threading.Thread):
    """Records any terminal window that becomes visible, however briefly."""

    def __init__(self):
        super().__init__(daemon=True)
        self.seen, self.stop, self.before = {}, False, None

    def visible(self):
        user, found = ctypes.windll.user32, {}
        proto = ctypes.WINFUNCTYPE(ctypes.c_int, ctypes.c_void_p, ctypes.c_void_p)

        def each(handle, _):
            name = ctypes.create_unicode_buffer(128)
            user.GetClassNameW(ctypes.c_void_p(handle), name, 128)
            if name.value in ("ConsoleWindowClass", "CASCADIA_HOSTING_WINDOW_CLASS") and user.IsWindowVisible(ctypes.c_void_p(handle)):
                title = ctypes.create_unicode_buffer(256)
                user.GetWindowTextW(ctypes.c_void_p(handle), title, 256)
                found[handle] = title.value
            return 1

        user.EnumWindows(proto(each), None)
        return found

    def run(self):
        self.before = set(self.visible())
        while not self.stop:
            for handle, title in self.visible().items():
                if handle not in self.before:
                    self.seen.setdefault(handle, f"{title} (after: {results[-1] if results else 'start'})")
            time.sleep(0.05)


def screenshot(path):
    """Evidence only; a hosted machine without a desktop simply has none."""
    try:
        powershell("Add-Type -AssemblyName System.Windows.Forms,System.Drawing;"
                   "$s=[System.Windows.Forms.SystemInformation]::VirtualScreen;"
                   "$b=New-Object System.Drawing.Bitmap $s.Width,$s.Height;"
                   "[System.Drawing.Graphics]::FromImage($b).CopyFromScreen($s.Location,[System.Drawing.Point]::Empty,$s.Size);"
                   f"$b.Save('{path}')")
    except AssertionError as exc:
        print("note: no screenshot:", str(exc)[-300:])


def windows_named():
    out = powershell("Get-Process msedge,chrome -ErrorAction SilentlyContinue | "
                     "Where-Object { $_.MainWindowTitle -eq 'DecompQuest' } | ForEach-Object { $_.MainWindowHandle.ToInt64() }; exit 0")
    return {int(handle) for handle in out.split()}


def check_quit_windows(exe, env, scratch):
    """Quit a second instance without losing the installed dashboard."""
    original = wait("the installed dashboard window", windows_named, 60)
    need(len(original) == 1, "only the installed dashboard is open")
    other = App(16478)
    for headless in (True, False):
        args = [str(exe), "--data", str(scratch / "other"), "--port", "16478"]
        if headless:
            args.append("--no-window")
        proc = subprocess.Popen(args, env=env)
        try:
            wait("the second dashboard", lambda: other.get("api/ping")["app"] == "sparecycles", 30)
            if not headless:
                second = wait("a separate app window", lambda: windows_named() - original, 60)
                need(len(second) == 1 and windows_named() == original | second, "both app windows are visible")
            other.post("api/quit", {})
            need(proc.wait(30) == 0, "the second instance exits on Quit")
            if not headless:
                handle = ctypes.c_void_p(second.pop())
                wait("the second window to be destroyed", lambda: not ctypes.windll.user32.IsWindow(handle), 30)
            need(windows_named() == original, "the installed dashboard window is still open")
            passed("headless Quit leaves the installed window alone" if headless else "Quit closes only its own window")
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.wait()


def clean_env():
    """What a gamer's PC has on PATH: Windows itself. None of the build machine's Python, Git or ninja."""
    env = dict(os.environ)
    if WINDOWS:
        root = os.environ["SystemRoot"]
        env = {k: v for k, v in env.items() if not k.upper().startswith(("GO", "PYTHON", "GITHUB_", "RUNNER_", "ACTIONS_", "PSMODULEPATH")) and k.upper() != "PATH"}
        env["PATH"] = ";".join([root + r"\System32", root, root + r"\System32\Wbem", root + r"\System32\WindowsPowerShell\v1.0"])
        for tool in ("git", "python", "ninja", "claude", "codex"):
            assert shutil.which(tool, path=env["PATH"]) is None, f"{tool} is on the clean PATH"
    return env


def install_like_a_user(exe, env, shots):
    local, roaming = Path(os.environ["LOCALAPPDATA"]), Path(os.environ["APPDATA"])
    downloads = Path.home() / "Downloads"
    downloads.mkdir(exist_ok=True)
    downloaded = downloads / "DecompQuest-windows-x64.exe"
    shutil.copyfile(exe, downloaded)
    Path(str(downloaded) + ":Zone.Identifier").write_text("[ZoneTransfer]\nZoneId=3\n")
    app = App(6420)
    first = subprocess.Popen([str(downloaded)], env=env, cwd=downloads)
    wait("the dashboard", lambda: app.get("api/ping")["app"] == "sparecycles", 60)
    need(first.wait(30) == 0, "the downloaded file installs, hands over to the installed copy and exits")
    installed = local / "Programs" / "DecompQuest" / "DecompQuest.exe"
    need(installed.read_bytes() == downloaded.read_bytes(), "installed copy is in the user's own profile")
    owner = powershell("(Get-Process -Id (Get-NetTCPConnection -LocalPort 6420 -State Listen).OwningProcess).Path")
    need(Path(owner) == installed, "the installed copy is the one serving the dashboard", owner)
    need(not os.path.exists(str(installed) + ":Zone.Identifier"), "installed copy carries no 'from the internet' mark")
    link = roaming / "Microsoft" / "Windows" / "Start Menu" / "Programs" / "DecompQuest.lnk"
    target = powershell(f"(New-Object -ComObject WScript.Shell).CreateShortcut('{link}').TargetPath")
    need(Path(target) == installed, "Start-menu shortcut opens the installed copy", target)
    key = r"HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\DecompQuest"
    entry = powershell(f"$e=Get-ItemProperty '{key}'; $e.DisplayName+'|'+$e.UninstallString")
    need(entry == f'DecompQuest|"{installed}" --uninstall', "listed in Installed apps for this user only", entry)
    with urllib.request.urlopen(app.base, timeout=30) as page:
        need(b"<title>DecompQuest</title>" in page.read(), "dashboard page loads")
    try:
        wait("the app window", windows_named, 60)
        passed("the app opens in its own window")
        time.sleep(4)
        screenshot(shots / "first-open.png")
        have_window = True
    except AssertionError as exc:
        print("NOTE: no app window was visible on this machine:", exc)
        have_window = False
    os.startfile(str(link))  # what clicking the Start-menu entry does
    time.sleep(8)
    count = powershell("@(Get-Process DecompQuest -ErrorAction SilentlyContinue).Count; exit 0")
    need(count == "1", "opening it again does not start a second copy", count)
    if have_window:
        titles = powershell("$n=0; Add-Type 'using System;using System.Text;using System.Runtime.InteropServices;public class W{public delegate bool P(IntPtr h,IntPtr l);[DllImport(\"user32.dll\")]public static extern bool EnumWindows(P p,IntPtr l);[DllImport(\"user32.dll\",CharSet=CharSet.Unicode)]public static extern int GetWindowText(IntPtr h,StringBuilder s,int n);[DllImport(\"user32.dll\")]public static extern bool IsWindowVisible(IntPtr h);public static int C(){int c=0;EnumWindows((h,l)=>{var s=new StringBuilder(256);GetWindowText(h,s,256);if(IsWindowVisible(h)&&s.ToString()==\"DecompQuest\")c++;return true;},IntPtr.Zero);return c;}}'; [W]::C()")
        need(titles == "1", "opening it again brings back the same window instead of a second one", titles)
    return app, roaming / "SpareCycles", installed


def install_ai_tools(app, data, env):
    seen = {"claude": [], "codex": []}
    for name in seen:
        app.post("api/provider/install", {"provider": name})

    def finished():
        steps = app.get("api/provider")["install"]
        for name in seen:
            if steps[name]["step"] not in seen[name]:
                seen[name].append(steps[name]["step"])
            assert not steps[name].get("error"), steps[name]
        return all(steps[name]["done"] for name in seen)

    wait("both AI tools to install", finished, 900, 0.2)
    for name in seen:
        need(app.get("api/provider")[name]["installed"], f"{name}: installed by the app's own button")
    print("codex steps shown:", seen["codex"][:3], "...", seen["codex"][-3:])
    need(any(" of " in s and "MB" in s for s in seen["codex"]), "codex: download shows size and progress")
    claude = Path.home() / ".local" / "bin" / ("claude" + EXE)
    codex = data / "tools" / "codex" / "bin" / ("codex" + EXE)
    for name, path in (("claude", claude), ("codex", codex)):
        out = subprocess.run([str(path), "--version"], env=env, capture_output=True, text=True, timeout=120)
        need(out.returncode == 0 and out.stdout.strip(), f"{name}: starts ({out.stdout.strip()})", out.stderr)
    state = app.get("api/provider")
    need(not state["claude"]["loggedIn"] and not state["codex"]["loggedIn"], "both report 'not signed in' without an account", state)
    return codex


def codex_sandbox(codex, data, env):
    """The app starts Codex read-only, in the sandbox that needs no administrator. Check it really holds."""
    python = data / "tools" / "venv" / "Scripts" / "python.exe"
    with tempfile.TemporaryDirectory(dir=Path.home()) as folder:
        command = [str(codex), "-c", 'windows.sandbox="unelevated"', "sandbox", "--permission-profile", ":read-only", "--",
                   str(python), "-c", "print('STARTED', flush=True); open('made.txt','w').write('x'); print('WROTE')"]
        out = subprocess.run(command, cwd=folder, env=env, capture_output=True, text=True, timeout=180,
                             creationflags=subprocess.CREATE_NO_WINDOW)  # how the app starts it
        need("STARTED" in out.stdout and "WROTE" not in out.stdout and not (Path(folder) / "made.txt").exists(),
             "codex: the no-administrator sandbox runs and cannot write", f"{out.returncode} {out.stdout} {out.stderr[-1500:]}")


def installed_ai_tools_are_confined(codex):
    """Start the real Claude Code and Codex with the app's options against a stand-in server: no account, no AI."""
    env = dict(os.environ, DQ_INSTALLED_AI="1")
    env["PATH"] = os.pathsep.join([str(Path.home() / ".local" / "bin"), str(codex.parent), env["PATH"]])
    out = subprocess.run(["go", "test", "-count=1", "-v", "-run", "TestInstalledAITools", "./app"], cwd=ROOT, env=env,
                         capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=900)
    print(out.stdout[-12000:], out.stderr[-3000:])
    need(out.returncode == 0 and "--- SKIP" not in out.stdout,
         "the installed Claude and Codex accept the start-up options, offer only the app's six tools and refuse a hostile AI")


def demo_finishes(app):
    """The one-minute demo: compile every recorded answer in the app and count the pieces that end up right."""
    pieces = app.get("api/demo")["pieces"]
    done = [p["id"] for p in pieces
            if any(app.post("api/demo/check", {"piece": p["id"], "code": t["code"]})["ok"] for t in p["tries"])]
    need(len(pieces) == len(done) == 14, "the demo finishes with 14 of 14 pieces", str(done))


def scan_finds_the_game(app, folder):
    """Setup's folder scan, on a folder with the game among other files."""
    (folder / "GameCube").mkdir(parents=True, exist_ok=True)
    (folder / "GameCube" / "score counter.dol").write_bytes(game())
    (folder / "GameCube" / "something else.dol").write_bytes(bytes(2048))
    (folder / "notes.txt").write_text("not a game")
    app.post("api/library/start", {"paths": [str(folder)]})

    def finished():
        now = app.post("api/library/status", {})
        return None if now["running"] else now

    now = wait("the folder scan", finished, 120)
    found = [m for m in now["matches"] if PROJECT in json.dumps(m)]
    need(len(found) == 1 and "score counter.dol" in json.dumps(found), "the folder scan finds the test game", json.dumps(now)[:2000])


def build_and_verify(app, data, work, stub, shots):
    demo_finishes(app)
    if WINDOWS:
        try:
            app.post("api/config", {"workDir": str(work) + " é"})
        except AssertionError as exc:
            need("plain English" in str(exc), "a work folder the old compilers cannot use is refused with a reason")
        else:
            raise AssertionError("a work folder with an accent was accepted")
    app.post("api/config", {"workDir": str(work), "provider": "claude", "remoteMode": "off", "cpuPct": 100, "ramPct": 50})
    app.post("api/projects/select", {"ids": [PROJECT]})
    wrong = bytearray(game())
    wrong[0x100] ^= 1
    q = "api/game/upload?" + urllib.parse.urlencode({"project": PROJECT, "name": "main.dol"})
    need(not app.post(q, bytes(wrong))["ok"], "a changed game file is refused")
    need(app.post(q, game())["ok"], "the right game file is accepted")
    scan_finds_the_game(app, data.parent / "My games é")
    project = work / "projects" / PROJECT
    # The template is downloaded by the app; our test game is laid over it the way finished pieces are.
    shutil.copytree(FIXTURE / "overlay", project / "accepted")
    tools = data / "tools" / "bin"
    tools.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(stub, tools / ("claude" + EXE))
    os.chmod(tools / ("claude" + EXE), 0o755)
    try:
        app.post("api/setup/finish", {})
    except AssertionError as exc:
        need("notice" in str(exc) and not app.get("api/state")["shift"]["active"], "the first shift is refused until the notice is ticked", str(exc))
    else:
        raise AssertionError("a shift started before the notice was ticked")
    app.post("api/setup/consent", {"agree": True})
    app.post("api/setup/finish", {})
    reasons, rejected = [], {}
    shot = False

    def finished():
        nonlocal shot
        state = app.get("api/state")
        live = state["live"]
        line = f"{live['mode']}: {live['reason']}"
        if not reasons or reasons[-1] != line:
            reasons.append(line)
            print("  dashboard says:", line, flush=True)
        if live["mode"] == "working" and not shot and WINDOWS:
            shot = True
            screenshot(shots / "working.png")
        for piece in state["pieces"]:
            if piece["status"] == "tricky":
                rejected[(piece["function"], piece["note"])] = piece["match"]
        if live["mode"] == "off" and "failed" in live["reason"]:
            raise AssertionError(live["reason"] + "\n" + "\n".join(live["log"] or []))
        ready = {p["function"] for p in state["pieces"] if p["status"] == "ready" and p["match"] == 100}
        if any("Problem:" in ln for ln in live["log"] or []):
            raise AssertionError("the app reported a problem:\n" + "\n".join(live["log"]))
        return ready == {"add_points", "best_of"} and state

    started = time.monotonic()
    try:
        state = wait("both pieces to be verified", finished, 1500)
    finally:
        app_log = data / "sparecycles.log"
        if app_log.exists():
            print("".join(app_log.read_text(encoding="utf-8", errors="replace").splitlines(True)[-12:]))
        log = tools / "stub.log"
        if log.exists():
            print(log.read_text(encoding="utf-8", errors="replace"))
        for (name, note), match in rejected.items():
            print(f"  rejected: {name}: {note} ({match:.1f}%)")
    app.post("api/shift", {"action": "stop"})
    if WINDOWS:
        screenshot(shots / "finished.png")
    print(f"first start to both pieces verified: {time.monotonic() - started:.0f}s")
    need(any("MB" in r and r.startswith("setup:") for r in reasons), "tool downloads show their size on the dashboard")
    need(any(n == "add_points" for n, _ in rejected), "a wrong answer is rejected")
    need(any(n == "best_of" and "trick" in note for n, note in rejected), "an answer that cheats with assembly is rejected")
    need(all(p["match"] == 100 for p in state["pieces"]), "both pieces end at 100%, judged by the app's own rebuild")
    verify = project / "verify"
    built = verify / "build" / "DQTEST" / "main.dol"
    need(built.read_bytes() == game(), "the rebuilt program is byte-for-byte the original")
    need((verify / "build" / "DQTEST" / "ok").exists(), "the project's own checksum step passed")
    need('Object(Matching, "score.c")' in (project / "accepted" / "configure.py").read_text(encoding="utf-8"),
         "the finished file is switched to 'matching'")
    need(b"\r\n" not in (project / "accepted" / "src" / "score.c").read_bytes(), "accepted source keeps the project's line endings")
    checks = (tools / "stub.log").read_text(encoding="utf-8", errors="replace")
    need("MATCH 100.000%" in checks, "the check the AI asks for works and reports a match")
    need("Downloading " not in checks, "the check reuses the build tools instead of downloading them again")
    snoops = [ln for ln in checks.splitlines() if ln.startswith("SNOOP ")]
    need(snoops and all(ln.startswith("SNOOP opened 0 ") for ln in snoops),
         "the AI session cannot open the game, the home folder, logins or anything else outside its folder", checks)
    listings = [ln for ln in checks.splitlines() if ln.startswith("LISTING ")]
    need(listings and all(ln == "LISTING 0 other functions, own function: true" for ln in listings),
         "the AI gets the original assembly of its own function only", checks)
    held = {hashlib.sha1(f.read_bytes()).hexdigest() for f in (project / "src").rglob("*") if f.is_file()}
    need(hashlib.sha1(game()).hexdigest() not in held and not (project / "src" / "orig").exists(), "no game file is in the AI's folder")


def uninstall(app, installed, data, work, env):
    subprocess.run([str(installed), "--uninstall", "--quiet"], env=env, check=True, timeout=120)
    wait("the app folder to go", lambda: not installed.parent.exists(), 60)
    passed("uninstall removes the app folder")
    link = Path(os.environ["APPDATA"]) / "Microsoft" / "Windows" / "Start Menu" / "Programs" / "DecompQuest.lnk"
    gone = powershell(r"Test-Path 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\DecompQuest'")
    need(not link.exists() and gone == "False", "uninstall removes the shortcut and the Installed apps entry")
    need((data / "config.json").exists() and (work / "projects" / PROJECT / "accepted").exists(),
         "uninstall keeps settings and finished work")
    need(not (data / "tools").exists(), "uninstall removes the downloaded tools")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--no-install", action="store_true")
    parser.add_argument("--evidence", type=Path, default=Path(tempfile.gettempdir()) / "dq-evidence")
    opts = parser.parse_args()
    opts.evidence.mkdir(parents=True, exist_ok=True)
    scratch = Path(tempfile.mkdtemp(prefix="dq-e2e-"))
    exe, stub = scratch / ("DecompQuest" + EXE), scratch / ("stub" + EXE)
    flags = f"-s -w -X main.version=0.0.0-test -X main.registryURL={serve_registry()}"
    go_build(exe, "./app", flags + (" -H=windowsgui" if WINDOWS else ""))
    go_build(stub, "./tools/windows_fixture/stubai")
    env = clean_env()
    if opts.no_install:
        # Windows user names have spaces and accents, and the app's own folder lives under the user name.
        data, work = scratch / "Đỗ José data", scratch / "DQ work"
        port = 16477
        env["SPARECYCLES_NO_TRAY"] = "1"
        proc = subprocess.Popen([str(exe), "--data", str(data), "--port", str(port), "--no-window"], env=env)
        app = App(port)
        try:
            wait("the dashboard", lambda: app.get("api/ping"), 30)
            build_and_verify(app, data, work, stub, opts.evidence)
        finally:
            proc.kill()
            log = data / "sparecycles.log"
            if log.exists():
                shutil.copyfile(log, opts.evidence / "app.log")
            shutil.rmtree(scratch, ignore_errors=True)
        print(f"{len(results)} checks passed")
        return
    if not WINDOWS:
        parser.error("the install test needs Windows; use --no-install here")
    if not os.environ.get("CI"):
        parser.error("this changes the current user's profile; it is meant for a throwaway test machine")
    watch = ConsoleWatch()
    watch.start()
    data, work = Path(os.environ["APPDATA"]) / "SpareCycles", Path.home() / "DQ work"
    try:
        app, data, installed = install_like_a_user(exe, env, opts.evidence)
        check_quit_windows(exe, env, scratch)
        codex = install_ai_tools(app, data, env)
        build_and_verify(app, data, work, stub, opts.evidence)
        need(not watch.seen, "no terminal window ever appeared", str(watch.seen))
        codex_sandbox(codex, data, env)
        need(not watch.seen, "no terminal window appears for commands in the Codex sandbox either", str(watch.seen))
        installed_ai_tools_are_confined(codex)
        uninstall(app, installed, data, work, env)
    finally:
        watch.stop = True
        for name in ("sparecycles.log", "state.json"):
            if (data / name).exists():
                shutil.copyfile(data / name, opts.evidence / name)
    print(f"{len(results)} checks passed")


if __name__ == "__main__":
    sys.stdout.reconfigure(encoding="utf-8")
    main()
