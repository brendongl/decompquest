"""DecompQuest's bridge to a decompdecomp save (https://github.com/n-delic/decompdecomp).

The app owns this file. The AI only reaches it through the app's check script (`try`), and the app judges every
result again with `verify`. decompdecomp's own judge compiles inside bubblewrap and refuses inline assembly,
pragmas and includes that leave the sandbox, so a match can only come from C or C++.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import shutil
import sys
from pathlib import Path

from decompnet import consoles, toolchains
from decompnet.app import saves
from decompnet.app.engine import RomNetwork

AGENT = "decompquest"
MANIFEST = "decompdecomp.json"


def say(*parts):
    print(*parts, file=sys.stderr, flush=True)


def emit(value):
    print("DQ-JSON " + json.dumps(value), flush=True)


def open_network(home: Path) -> RomNetwork:
    # Without bubblewrap decompdecomp compiles unsandboxed. The C here is written by an AI, so refuse instead.
    if not shutil.which("bwrap"):
        raise SystemExit("bubblewrap (bwrap) is not installed. Install it, then press Start again.")
    internal = home / ".decomp"
    internal.mkdir(parents=True, exist_ok=True)
    return RomNetwork(internal / "decomp.db", home)


def project(net, slug):
    return net._project(slug)


def totals(net, slug) -> dict:
    proj = project(net, slug)
    row = net.store.one(
        "SELECT COUNT(*) AS total, SUM(status='matched') AS matched, SUM(status='open') AS open, "
        "SUM(size) AS total_bytes, SUM(CASE WHEN status='matched' THEN size ELSE 0 END) AS matched_bytes "
        "FROM functions WHERE project_id=? AND status IN ('open','matched')", proj["id"])
    return {key: row[key] or 0 for key in ("total", "matched", "open", "total_bytes", "matched_bytes")}


def setup(args):
    save = Path(args.save)
    manifest = json.loads((save / MANIFEST).read_text(encoding="utf-8"))
    if manifest.get("format") != 1 or manifest.get("platform") != "ps2":
        raise SystemExit("This adapter only reads format-1 PlayStation 2 decompdecomp saves.")
    wanted = {manifest["compiler"]["toolchain"]} | {r["toolchain"] for r in manifest.get("compiler_ranges") or []}
    for tool in sorted(wanted):
        if not tool.startswith("ee-gcc-"):
            raise SystemExit(f"The save asks for an unexpected compiler: {tool}")
        toolchains.ensure(tool, log=say)
    # Compiler settings are data here, never commands or extra folders to mount.
    for entry in [manifest["compiler"], *(manifest.get("compiler_ranges") or [])]:
        extra = set(entry) - {"toolchain", "flags", "timeout", "start", "end"}
        if extra:
            raise SystemExit(f"The save has unsupported compiler settings: {sorted(extra)}")
    net = open_network(Path(args.home))
    result = saves.restore(net, str(save), Path(args.game), log=say)
    emit({"slug": result["slug"], "restored": result["matched"], "lost": len(result["lost"]),
          **totals(net, result["slug"])})


def sync(args):
    """Mark what the project has matched since the import, without judging everything again."""
    manifest = json.loads((Path(args.save) / MANIFEST).read_text(encoding="utf-8"))
    net = open_network(Path(args.home))
    proj = project(net, args.slug)
    with net.store.tx() as db:
        for name, info in (manifest.get("functions") or {}).items():
            if "matched_by" in info:
                db.execute("UPDATE functions SET status='matched' WHERE project_id=? AND (name=? OR vram=?)",
                           (proj["id"], name, info.get("vram")))
    emit({"slug": args.slug, "lost": 0, **totals(net, args.slug)})


def identify(args):
    data = Path(args.game)
    emit({"sha1": consoles.identify(data).read_game(data, data.name).info["sha1"]})


def pick(args):
    net = open_network(Path(args.home))
    proj = project(net, args.slug)
    skip = set(json.loads(Path(args.skip).read_text(encoding="utf-8")) if args.skip else [])
    rows = net.store.all(
        "SELECT name, vram, size, n_insns, best_score, abandons, unit FROM functions "
        "WHERE project_id=? AND status='open' AND size>8", proj["id"])
    # Small functions first, and among those of a similar size the closest saved attempt.
    rows = sorted(rows, key=lambda r: (r["abandons"] or 0, r["n_insns"] // 24,
                                       r["best_score"] if r["best_score"] is not None else 10**9, r["n_insns"]))
    row = next((r for r in rows if r["name"] not in skip), None)
    if row is None:
        emit({"name": ""})
        return
    agent, _ = net.local_agent(AGENT)
    with net.store.tx() as db:  # one worker: an old claim is only a leftover of an interrupted run
        db.execute("DELETE FROM claims WHERE agent_id=?", (agent.id,))
    brief = net.claim(agent, args.slug, row["name"])
    context = net._context(proj["id"], row["unit"])["header"]
    work = Path(args.work)
    work.mkdir(parents=True, exist_ok=True)
    (work / "context.h").write_text(context, encoding="utf-8", newline="\n")
    (work / "brief.md").write_text(brief, encoding="utf-8", newline="\n")
    best = net.store.one("SELECT best_source, seed FROM functions WHERE project_id=? AND name=?",
                         proj["id"], row["name"])
    (work / "attempt.c").write_text(best["best_source"] or best["seed"] or "", encoding="utf-8", newline="\n")
    emit({"name": row["name"], "vram": row["vram"], "size": row["size"], "unit": row["unit"] or ""})


def judge(net, slug, name, source_path: Path) -> tuple[bool, float, str]:
    """(matched, percent, report) for one C file, judged without recording anything."""
    from decompnet import scoring

    fn = net._function(name, slug)
    proj = project(net, slug)
    source = source_path.read_text(encoding="utf-8")
    context = net._context(proj["id"], fn["unit"])["header"]
    result = net._compile(proj, context, source, fn)
    if not result.ok:
        return False, 0.0, "COMPILE ERROR\n" + result.log.strip()[-4000:]
    candidate, verdict, problems = net._evaluate(fn, proj, result.obj)
    if candidate is None:
        return False, 0.0, f"Compiled, but no function named {name} is in the object. Keep that exact name."
    diff = scoring.diff(net._target_obj(fn, proj), candidate)
    matched = bool(verdict) if verdict is not None else diff.bytes_match
    if matched:
        return True, 100.0, "MATCH: byte-identical to the game"
    percent = min(99.99, max(0.0, float(diff.percent or 0)))
    notes = "".join(f"\n- {p}" for p in problems)
    return False, percent, f"NOT A MATCH ({percent:.2f}%)\n{diff.render()}{notes}"


def check(args):
    net = open_network(Path(args.home))
    matched, percent, report = judge(net, args.slug, args.name, Path(args.source))
    if args.command == "try":
        print(report)
        print(f"MATCH {percent:.3f}% for {args.name}")
        return
    emit({"matched": matched, "percent": percent, "report": report[:2000]})


def accept(args):
    """Record a verified match in the app's own database, so it is never handed out again."""
    net = open_network(Path(args.home))
    agent, _ = net.local_agent(AGENT)
    with net.store.tx() as db:
        db.execute("DELETE FROM claims WHERE agent_id=?", (agent.id,))
    result = net.attempt(agent, args.name, Path(args.source).read_text(encoding="utf-8"), args.slug)
    emit({"matched": bool(result["matched"]) or
          net._function(args.name, args.slug)["status"] == "matched", **totals(net, args.slug)})


def give_up(args):
    net = open_network(Path(args.home))
    agent, _ = net.local_agent(AGENT)
    fn = net._function(args.name, args.slug)
    with net.store.tx() as db:
        db.execute("DELETE FROM claims WHERE agent_id=?", (agent.id,))
        db.execute("UPDATE functions SET abandons = abandons + 1 WHERE id=?", (fn["id"],))
    emit({"ok": True})


def manifest(args):
    """Upstream's decompdecomp.json with these functions marked matched, written the way decompdecomp writes it.

    Prints which names still need handing in: ones upstream has matched in the meantime are left out.
    """
    original = Path(args.manifest).read_text(encoding="utf-8")
    data = json.loads(original)
    names = json.loads(Path(args.names).read_text(encoding="utf-8"))
    functions = data["functions"]
    layout = {f["name"]: f["vram"] for f in data.get("layout") or []}
    by_vram = {info["vram"]: key for key, info in functions.items()}
    todo = []
    for name, vram in names.items():
        key = name if name in functions else by_vram.get(layout.get(name, vram))
        if key is not None and "matched_by" in functions[key]:
            continue
        if key is not None and key != name:
            del functions[key]
        functions[name] = {"vram": layout.get(name, vram), "matched_by": args.who, "readable": False}
        todo.append(name)
    indent = 1 if "\n \"" in original[:200] else 2
    text = json.dumps(data, indent=indent, ensure_ascii="\\u" in original) + "\n"
    Path(args.out).write_text(text, encoding="utf-8", newline="\n")
    emit({"names": todo, "sha256": hashlib.sha256(text.encode()).hexdigest()})


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)

    def command(name, run, *options):
        p = sub.add_parser(name)
        for option in options:
            p.add_argument(option, required=option != "--skip")
        p.set_defaults(run=run)

    command("identify", identify, "--game")
    command("sync", sync, "--home", "--slug", "--save")
    command("setup", setup, "--home", "--save", "--game")
    command("pick", pick, "--home", "--slug", "--work", "--skip")
    command("try", check, "--home", "--slug", "--name", "--source")
    command("verify", check, "--home", "--slug", "--name", "--source")
    command("accept", accept, "--home", "--slug", "--name", "--source")
    command("give-up", give_up, "--home", "--slug", "--name")
    command("manifest", manifest, "--manifest", "--names", "--out", "--who")
    args = parser.parse_args()
    args.run(args)


if __name__ == "__main__":
    main()
