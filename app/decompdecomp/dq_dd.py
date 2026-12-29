"""DecompQuest's bridge to a decompdecomp save (https://github.com/n-delic/decompdecomp).

The app owns this file. The AI only reaches it through the app's check script (`try`), and the app judges every
result again with `verify`. decompdecomp's own judge compiles inside bubblewrap and refuses inline assembly,
pragmas and includes that leave the sandbox, so a match can only come from C or C++.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import shutil
import sqlite3
import sys
import time
from itertools import chain
from pathlib import Path

from decompnet import consoles, toolchains
from decompnet.network import NetworkError
from decompnet.app.engine import RomNetwork
from decompnet.rom.symbols import AUTO_NAME

AGENT = "decompquest"
MANIFEST = "decompdecomp.json"
LESSON_PREFIX = "[Worker observation] "
LESSON_LIMIT = 64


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


def listed(manifest: dict) -> set[tuple[int, str]]:
    """Keep each tracked name, even when an overlay shares a main-program address."""
    aside = {f.get("vram") for f in manifest.get("set_aside") or []}
    return {(f["vram"], f["name"]) for f in manifest.get("layout") or [] if f["vram"] not in aside}


def tracked(home: Path, manifest: dict | None = None) -> set[tuple[int, str]]:
    """The addresses to work on and count. Our import can find more code (overlays) than the project tracks."""
    path = home / "tracked.json"
    if manifest is not None:
        path.write_text(json.dumps(sorted(listed(manifest))), encoding="utf-8")
    return {(vram, name) for vram, name in json.loads(path.read_text(encoding="utf-8"))}


def reserve_name(held: set[str], base: str, rowid: int) -> str:
    name = base
    suffix = rowid
    while name in held:
        name = f"{base}__{suffix}"
        suffix += 1
    held.add(name)
    return name


def align_names(net, slug: str, manifest: dict):
    """Give our functions and symbols the project's names before its saved work is put back.

    A game can hold two functions of one name (ResetEE, ResetEE_2), and versions of decompdecomp differ in which
    one gets the plain name. The project's files and new matches must use the project's choice. An overlay can
    load over the main program, so the unit and size distinguish functions at the same address.
    """
    pid = project(net, slug)["id"]
    overlays = overlay_units(net, pid)
    displaced = {}
    layout = {f["name"]: (f["vram"], f["size"]) for f in manifest.get("layout") or []}
    functions = layout.copy()
    symbols = {}
    for s in manifest.get("symbols") or []:
        if s["name"] not in layout:
            symbols[s["address"]] = (s["name"], None)
            if s["kind"] == "func":  # the main function may only be named in the symbol list
                functions[s["name"]] = (s["address"], s["size"])
    # The symbol table has no unit. Keep the layout's precedence for its address-based lookup.
    symbols.update({address: (name, size) for name, (address, size) in layout.items()})
    with net.store.tx() as db:
        for table, column in (("functions", "vram"), ("symbols", "address")):
            unit = "unit" if table == "functions" else "NULL AS unit"
            rows = db.execute(f"SELECT rowid AS id, name, {column} AS address, size, {unit} FROM {table} "
                              "WHERE project_id=?", (pid,)).fetchall()

            candidates = {}
            for row in rows:
                candidates.setdefault(row["address"], []).append(row)
            if table == "functions":
                # Reserve explicitly named overlays before considering unprefixed matches.
                names = sorted(functions.items(), key=lambda item: not item[0].startswith("ovl_"))
            else:
                names = [(name, (address, size)) for address, (name, size) in symbols.items()]
            want = {}
            for name, (address, size) in names:
                at_address = candidates.get(address, ())
                available = [r for r in at_address if r["id"] not in want
                             and (table == "symbols" or fits_unit(name, r["unit"], overlays))]
                if not available and table == "functions" and not name.startswith("ovl_"):
                    # Without available main code here, keep an exact existing overlay match.
                    available = [r for r in at_address if r["id"] not in want and r["name"] == name
                                 and (size is None or r["size"] == size)]
                if available:
                    row = min(available, key=lambda r: (size is not None and r["size"] != size,
                                                        r["name"] != name, r["id"]))
                    want[row["id"]] = name
            if table == "functions":
                # The import can know overlays absent from the save. Move their names only
                # to an unambiguous row left over after the project's choices.
                imported = {}
                for row in rows:
                    name = row["name"]
                    if name in functions or not misfiled(name, row["unit"], overlays):
                        continue
                    targets = [r for r in candidates[row["address"]] if r["id"] not in want
                               and fits_unit(name, r["unit"], overlays)
                               and not fits_unit(r["name"], r["unit"], overlays)]
                    if len(targets) == 1:
                        imported.setdefault(targets[0]["id"], []).append(name)
                for rowid, choices in imported.items():
                    if len(choices) == 1:
                        want[rowid] = choices[0]
            used = {name for name, _ in names}
            held = used | set(want.values()) | {r["name"] for r in rows if r["id"] not in want}
            for row in rows:  # anyone else holding one of those names moves aside
                if row["id"] in want:
                    continue
                if table == "functions" and misfiled(row["name"], row["unit"], overlays):
                    base = f"func_{row['address']:08X}"
                elif row["name"] in used:
                    base = f"{row['name']}__{row['address']:08X}_{row['id']}"
                else:
                    continue
                want[row["id"]] = reserve_name(held, base, row["id"])
            changed = [r for r in rows if r["id"] in want and want[r["id"]] != r["name"]]
            held.update(row["name"] for row in rows)
            for row in changed:  # out of the way first: two rows can be swapping names
                rowid = row["id"]
                # A misplaced name refers to the overlay, not the row losing the name.
                target = None if misfiled(row["name"], row["unit"], overlays) else want[rowid]
                displaced.setdefault(row["name"], (target, row["address"], rowid))
                temporary = reserve_name(held, f"__dq_{rowid}", rowid)
                db.execute(f"UPDATE {table} SET name=? WHERE rowid=?", (temporary, rowid))
            for row in changed:
                db.execute(f"UPDATE {table} SET name=? WHERE rowid=?", (want[row["id"]], row["id"]))
        known = {r["name"] for r in db.execute("SELECT name FROM symbols WHERE project_id=?", (pid,))}
        for s in manifest.get("symbols") or []:  # names the project gave that the game file does not have
            if s["name"] not in known:
                db.execute("INSERT INTO symbols(project_id,name,address,size,kind) VALUES(?,?,?,?,?)",
                           (pid, s["name"], s["address"], s["size"], s["kind"]))
                known.add(s["name"])
        public_names_only(db, pid, manifest, displaced, overlays)
    net._syms.pop(pid, None)
    net._xrefs.pop(pid, None)


def public_names_only(db, pid: int, manifest: dict, displaced, overlays):
    """Use only names the project's own tools can resolve: its symbol list, and address names (func_00123450).

    Our import may read more debug names from the disc than the project's save has. Code that used one of those
    would not link for anybody else.
    """
    public = {s["name"] for s in manifest.get("symbols") or []}
    public |= {f["name"] for f in manifest.get("layout") or []}
    symbols = db.execute("SELECT rowid AS id, name, address, kind FROM symbols WHERE project_id=?", (pid,)).fetchall()
    held = {r["name"] for r in symbols}
    rows = db.execute("SELECT id, name, unit, vram, asm, seed FROM functions WHERE project_id=?", (pid,)).fetchall()
    reserved = public | held | {r["name"] for r in rows}
    mapping, renamed = {}, {}
    overlay_names = {}
    for row in rows:
        name = row["name"]
        if (row["unit"] or "").startswith("ovl_"):
            key = (row["vram"], row["unit"])
            overlay_names[key] = name if key not in overlay_names else None
        if name in public or AUTO_NAME.match(name):
            continue
        auto = f"func_{row['vram']:08X}"
        # Keep the overlay's local identity. Its alias must not name other code at this address.
        mapping[name] = reserve_name(reserved, auto, row["id"])
        if mapping[name] == auto and not name.startswith("ovl_"):
            renamed[name] = auto
    for old, (target, address, rowid) in displaced.items():
        if old in public or AUTO_NAME.match(old) or old in mapping:
            continue
        if target is None:
            target = overlay_names.get((address, overlay_unit(old, overlays)))
        mapping[old] = (mapping.get(target, target) if target is not None
                        else reserve_name(reserved, f"func_{address:08X}", rowid))
    for row in symbols:
        name = row["name"]
        if name in public or AUTO_NAME.match(name):
            continue
        auto = f"{'func' if row['kind'] == 'func' else 'D'}_{row['address']:08X}"
        mapping.setdefault(name, auto)
        if auto in held:
            db.execute("DELETE FROM symbols WHERE rowid=?", (row["id"],))
        else:
            db.execute("UPDATE symbols SET name=? WHERE rowid=?", (auto, row["id"]))
            held.add(auto)
    # A draft can reference a function that appears later in the database.
    for row in rows:
        name = renamed.get(row["name"], row["name"])
        asm, seed = (rename(text, mapping) for text in (row["asm"], row["seed"]))
        if (name, asm, seed) != (row["name"], row["asm"], row["seed"]):
            db.execute("UPDATE functions SET name=?, asm=?, seed=? WHERE id=?", (name, asm, seed, row["id"]))


def rename(text, mapping):
    """Rename symbols where assembly or a machine draft refers to them. The first word of an assembly line is its
    instruction and stays: a game can have functions called `div` or `abs`."""
    if not text:
        return text
    word = re.compile(r"(?<![\w$.>])[A-Za-z_][A-Za-z0-9_$]*")

    def line(value):
        head = re.match(r"\s*(?:/\*.*?\*/)?\s*[.\w]+(?=\s|$)", value) if "/*" in value else None
        keep = head.end() if head else 0
        return value[:keep] + word.sub(lambda m: mapping.get(m[0], m[0]), value[keep:])

    return "\n".join(line(value) for value in text.split("\n"))


def put_back(net, slug: str, save: Path, manifest: dict):
    """Load the project's saved work in one write.

    Its existing matches are not compiled again: they are the project's own record, and nothing DecompQuest sends
    depends on them. Every new match is compiled and compared, twice, before it leaves this computer.
    """
    align_names(net, slug, manifest)
    say("loading the project's splits, settings and saved work")
    # Names are already aligned. decompdecomp's own renaming goes by address, which overlays share.
    net.apply_remote_layout(slug, manifest.get("layout") or [], [])
    proj = project(net, slug)
    pid = proj["id"]

    def configure(cfg):
        cfg["compiler"] = manifest["compiler"]
        cfg["compiler_ranges"] = manifest.get("compiler_ranges") or []
        cfg["instructions"] = manifest.get("instructions") or ""

    net._update_cfg(slug, configure)
    agent, _ = net.local_agent("restored")
    with net.store.tx() as db:
        for text in manifest.get("knowledge") or []:
            db.execute("INSERT INTO knowledge(project_id, text, status, created_at, decided_at) VALUES(?,?,?,?,?)",
                       (pid, text, "accepted", time.time(), time.time()))
    refresh(net, slug, save, manifest, agent)
    ids = {r["name"]: r["id"] for r in net.store.all("SELECT id, name FROM functions WHERE project_id=? "
                                                    "AND status='open'", pid)}
    notes = {}
    for note in manifest.get("notes") or []:
        if note.get("function") in ids:
            notes.setdefault(note["function"], []).append(note["text"])
    with net.store.tx() as db:
        db.executemany("INSERT INTO notes(project_id,function_id,agent_id,text,created_at) VALUES(?,?,?,?,?)",
                       [(pid, ids[name], agent.id, text, time.time())
                        for name, texts in notes.items() for text in texts[-4:]])


def refresh(net, slug: str, save: Path, manifest: dict, agent):
    """Mark what the project has matched and take over its closest attempts."""
    pid = project(net, slug)["id"]
    for unit, file in (manifest.get("headers") or {}).items():
        header = (save / "include" / file).resolve()
        if not header.is_relative_to((save / "include").resolve()) or not header.is_file():
            continue
        text = header.read_text(encoding="utf-8")
        if text == net._context(pid, unit)["header"]:
            continue
        with net.store.tx() as db:
            db.execute("INSERT INTO context_versions(project_id,version,header,agent_id,message,created_at,unit) "
                       "VALUES(?,?,?,?,?,?,?)", (pid, net._next_version(db, pid), text, agent.id,
                                                 "restored from a save", time.time(), unit))

    def source(folder, name):
        path = save / folder / f"{name}.c"
        if path.is_symlink() or not path.resolve().is_relative_to((save / folder).resolve()) or not path.is_file():
            return None
        return path.read_text(encoding="utf-8", errors="replace")

    matched, best = [], []
    for name, info in (manifest.get("functions") or {}).items():
        if "matched_by" in info:
            matched.append((source("src", name), agent.id, time.time(), pid, name))
        elif info.get("best_score") is not None and (text := source("best", name)):
            best.append((info["best_score"], text, agent.id, pid, name, info["best_score"]))
    with net.store.tx() as db:
        db.executemany("UPDATE functions SET status='matched', matched_source=COALESCE(?, matched_source), "
                       "matched_agent_id=?, matched_at=? WHERE project_id=? AND name=?", matched)
        db.executemany("UPDATE functions SET best_score=?, best_source=?, best_agent_id=? WHERE project_id=? "
                       "AND name=? AND status='open' AND (best_score IS NULL OR best_score>?)", best)


def totals(net, slug, keep: set[tuple[int, str]]) -> dict:
    proj = project(net, slug)
    rows = [r for r in net.store.all("SELECT name, vram, size, status FROM functions WHERE project_id=?",
                                     proj["id"]) if (r["vram"], r["name"]) in keep]
    done = [r for r in rows if r["status"] == "matched"]
    return {"total": len(rows), "matched": len(done), "open": sum(r["status"] == "open" for r in rows),
            "total_bytes": sum(r["size"] for r in rows), "matched_bytes": sum(r["size"] for r in done)}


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
    home, game = Path(args.home), Path(args.game)
    if consoles.identify(game).read_game(game, game.name).info["sha1"] != manifest["game"]["sha1"]:
        raise SystemExit("That is not the same game as this save.")
    net = open_network(home)
    slug = net.import_rom(game, confirmed=True, name=game.name, log=say)
    put_back(net, slug, save, manifest)
    emit({"slug": slug, **totals(net, slug, tracked(home, manifest))})


def sync(args):
    """Take over what the project has matched since the import. The disc is not needed again."""
    save = Path(args.save)
    manifest = json.loads((save / MANIFEST).read_text(encoding="utf-8"))
    net = open_network(Path(args.home))
    align_names(net, args.slug, manifest)
    agent, _ = net.local_agent("restored")
    refresh(net, args.slug, save, manifest, agent)
    emit({"slug": args.slug, **totals(net, args.slug, tracked(Path(args.home), manifest))})


def identify(args):
    data = Path(args.game)
    emit({"sha1": consoles.identify(data).read_game(data, data.name).info["sha1"]})


def fragment(asm: str) -> bool:
    """A piece of a function, not a whole one: no C makes it, so it is never handed out.

    It restores the return address it never saved, or ends without leaving.
    """
    ops = [m.group(1).strip() for m in re.finditer(r"^\s*(?:/\*.*?\*/)?\s*((?:[a-z][\w.]*)(?:[ \t][^\n]*)?)$", asm or "", re.M)]
    ops = [o for o in ops if not o.startswith(("glabel", "endlabel", "nop"))]
    if not ops:
        return True
    restores = any(re.match(r"(ld|lw|lq)\s+\$31,.*\(\$29\)", o) for o in ops)
    saves = any(re.match(r"(sd|sw|sq)\s+\$31,.*\(\$29\)", o) for o in ops)
    leaves = any(re.match(r"(jr|j|b|syscall|eret)\b", o) for o in ops[-3:])
    return (restores and not saves) or not leaves


def claim_first(net, agent, slug, candidates):
    """The first candidate nobody else holds: a worker killed mid-task keeps its claim for a few minutes."""
    for row in candidates:
        try:
            return row, net.claim(agent, slug, row["name"])
        except NetworkError:
            # Let claim handle expiry and races. Only skip a confirmed competing owner.
            if not net.store.one("SELECT 1 FROM claims WHERE function_id=? AND agent_id<>?", row["id"], agent.id):
                raise
    return None, None


def pick(args):
    net = open_network(Path(args.home))
    proj = project(net, args.slug)
    overlays = overlay_units(net, proj["id"])
    skip = set(json.loads(Path(args.skip).read_text(encoding="utf-8")) if args.skip else [])
    keep = tracked(Path(args.home))
    rows = [r for r in net.store.all(
        "SELECT id, name, vram, size, n_insns, best_score, abandons, unit, asm FROM functions "
        "WHERE project_id=? AND status='open' AND size>8", proj["id"]) if (r["vram"], r["name"]) in keep]
    # Small functions first, and among those of a similar size the closest saved attempt.
    rows = sorted(rows, key=lambda r: (r["abandons"] or 0, r["n_insns"] // 24,
                                       r["best_score"] if r["best_score"] is not None else 10**9, r["n_insns"]))
    candidates = (r for r in rows if r["name"] not in skip and not misfiled(r["name"], r["unit"], overlays)
                  and not fragment(r["asm"]))
    first = next(candidates, None)
    if first is None:
        emit({"name": ""})
        return
    agent, _ = net.local_agent(args.agent or AGENT)
    with net.store.tx() as db:  # each worker has one name, so an old claim is left over from an interrupted run
        db.execute("DELETE FROM claims WHERE agent_id=? AND function_id IN "
                   "(SELECT id FROM functions WHERE project_id=?)", (agent.id, proj["id"]))
    row, brief = claim_first(net, agent, args.slug, chain((first,), candidates))
    if row is None:
        emit({"name": ""})
        return
    context = net._context(proj["id"], row["unit"])["header"]
    work = Path(args.work)
    work.mkdir(parents=True, exist_ok=True)
    (work / "context.h").write_text(context, encoding="utf-8", newline="\n")
    (work / "brief.md").write_text(brief, encoding="utf-8", newline="\n")
    learned = [r["text"] for r in net.store.all(
        "SELECT text FROM knowledge WHERE project_id=? AND status='accepted' ORDER BY id", proj["id"])]
    instructions = json.loads(proj["config"]).get("instructions") or ""
    (work / "knowledge.md").write_text(
        "# What earlier workers learned about this game's compiler\n\n" + instructions + "\n"
        + "".join(f"\n- {text}\n" for text in learned), encoding="utf-8", newline="\n")
    best = net.store.one("SELECT best_source, seed FROM functions WHERE project_id=? AND name=?",
                         proj["id"], row["name"])
    (work / "attempt.c").write_text(best["best_source"] or best["seed"] or "", encoding="utf-8", newline="\n")
    emit({"name": row["name"], "vram": row["vram"], "size": row["size"], "unit": row["unit"] or ""})


def overlay_units(net, pid):
    """Check longer units first so ovl_X cannot claim ovl_X_Y's functions."""
    rows = net.store.all("SELECT DISTINCT unit FROM functions WHERE project_id=?", pid)
    return sorted((r["unit"] for r in rows if (r["unit"] or "").startswith("ovl_")), key=len, reverse=True)


def overlay_unit(name, overlays):
    return next((u for u in overlays if name.startswith(f"{u}_")), None)


def fits_unit(name: str, unit: str, overlays) -> bool:
    if not name.startswith("ovl_"):
        return not (unit or "").startswith("ovl_")
    return bool(unit) and unit == overlay_unit(name, overlays)


def misfiled(name: str, unit: str, overlays) -> bool:
    """An overlay's function name sitting on other code: a match there would be filed under the wrong one."""
    return name.startswith("ovl_") and not fits_unit(name, unit, overlays)


def judge(net, slug, name, source_path: Path) -> tuple[bool, float, str]:
    """(matched, percent, report) for one C file, judged without recording anything."""
    from decompnet import scoring

    fn = net._function(name, slug)
    proj = project(net, slug)
    if misfiled(name, fn["unit"], overlay_units(net, proj["id"])):
        # The project's ovl_ names are that overlay's functions. A match of other code at the same address
        # would be filed under the wrong one.
        return False, 0.0, f"{name} names an overlay function, but here it points at other code. Nothing to do."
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


def normalize_lesson(text):
    return " ".join(text.split()) if isinstance(text, str) else None


def record_lesson(net, pid, raw):
    """Keep one printable line from a verified worker. Never displace the save's own knowledge."""
    if not raw or len(raw) > 400:
        return
    try:
        text = raw.decode("utf-8").removesuffix("\n").removesuffix("\r")
    except UnicodeDecodeError:
        return
    if not text.isprintable() or not text.strip():
        return
    text = normalize_lesson(text)
    now = time.time()
    # Check and insert in one statement so simultaneous matches respect both limits.
    with net.store.tx() as db:
        db.create_function("dq_normalize_lesson", 1, normalize_lesson)
        db.execute("""
            INSERT INTO knowledge(project_id, text, status, created_at, decided_at)
            SELECT ?, ?, 'accepted', ?, ?
            WHERE NOT EXISTS (SELECT 1 FROM knowledge WHERE project_id=? AND status='accepted'
                              AND dq_normalize_lesson(text) IN (?, ?))
              AND (SELECT count(*) FROM knowledge WHERE project_id=? AND status='accepted'
                   AND text LIKE ?) < ?
        """, (pid, LESSON_PREFIX + text, now, now, pid, text, LESSON_PREFIX + text,
              pid, LESSON_PREFIX + "%", LESSON_LIMIT))


def accept(args, lesson=b""):
    """Record a verified match in the app's own database, so it is never handed out again."""
    net = open_network(Path(args.home))
    agent, _ = net.local_agent(args.agent or AGENT)
    fn = net._function(args.name, args.slug)
    with net.store.tx() as db:
        db.execute("DELETE FROM claims WHERE agent_id=? AND function_id=?", (agent.id, fn["id"]))
    result = net.attempt(agent, args.name, Path(args.source).read_text(encoding="utf-8"), args.slug)
    if result["matched"] and lesson:
        try:
            record_lesson(net, project(net, args.slug)["id"], lesson)
        except sqlite3.Error:
            say("Could not save the optional compiler observation. The match is safe.")
    emit({"done": bool(result["matched"]) or
          net._function(args.name, args.slug)["status"] == "matched",
          **totals(net, args.slug, tracked(Path(args.home)))})


def give_up(args):
    net = open_network(Path(args.home))
    agent, _ = net.local_agent(args.agent or AGENT)
    fn = net._function(args.name, args.slug)
    with net.store.tx() as db:
        db.execute("DELETE FROM claims WHERE agent_id=? AND function_id=?", (agent.id, fn["id"]))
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
            p.add_argument(option, required=option not in ("--skip", "--agent"))
        p.set_defaults(run=run)

    command("identify", identify, "--game")
    command("sync", sync, "--home", "--slug", "--save")
    command("setup", setup, "--home", "--save", "--game")
    command("pick", pick, "--home", "--slug", "--work", "--skip", "--agent")
    command("try", check, "--home", "--slug", "--name", "--source")
    command("verify", check, "--home", "--slug", "--name", "--source")
    # Consume the optional lesson before starting any compiler processes.
    command("accept", lambda a: accept(a, sys.stdin.buffer.read(401)),
            "--home", "--slug", "--name", "--source", "--agent")
    command("give-up", give_up, "--home", "--slug", "--name", "--agent")
    command("manifest", manifest, "--manifest", "--names", "--out", "--who")
    args = parser.parse_args()
    args.run(args)


if __name__ == "__main__":
    main()
