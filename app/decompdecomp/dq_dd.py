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
import sys
import time
from collections import Counter
from itertools import chain
from pathlib import Path

from decompnet import consoles, toolchains
from decompnet.network import NetworkError
from decompnet.app.engine import RomNetwork
from decompnet.rom.symbols import AUTO_NAME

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


def listed(manifest: dict) -> dict[int, tuple[str, int]]:
    """{address: (name, size)} of the functions the project tracks and has not set aside."""
    aside = {f.get("vram") for f in manifest.get("set_aside") or []}
    return {f["vram"]: (f["name"], f["size"]) for f in manifest.get("layout") or [] if f["vram"] not in aside}


def tracked(home: Path, manifest: dict | None = None) -> set[tuple[int, str]]:
    """The addresses to work on and count. Our import can find more code (overlays) than the project tracks."""
    path = home / "tracked.json"
    if manifest is not None:
        path.write_text(json.dumps(sorted((vram, name) for vram, (name, _) in listed(manifest).items())),
                        encoding="utf-8")
    return {(vram, name) for vram, name in json.loads(path.read_text(encoding="utf-8"))}


def align_names(net, slug: str, manifest: dict):
    """Give our functions and symbols the project's names before its saved work is put back.

    A game can hold two functions of one name (ResetEE, ResetEE_2), and versions of decompdecomp differ in which
    one gets the plain name. The project's files and new matches must use the project's choice. An overlay can
    load over the main program, so an address alone does not pick a function: its size does too.
    """
    pid = project(net, slug)["id"]
    layout = {f["vram"]: (f["name"], f["size"]) for f in manifest.get("layout") or []}
    taken = {name for name, _ in layout.values()}
    symbols = {s["address"]: s["name"] for s in manifest.get("symbols") or [] if s["name"] not in taken}
    symbols.update({address: name for address, (name, _) in layout.items()})
    with net.store.tx() as db:
        for table, column in (("functions", "vram"), ("symbols", "address")):
            unit = "unit" if table == "functions" else "NULL AS unit"
            rows = db.execute(f"SELECT rowid AS id, name, {column} AS address, size, {unit} FROM {table} "
                              "WHERE project_id=?", (pid,)).fetchall()

            def other_part(row):  # an ovl_X_ name means overlay X's function, not one at the same address
                target = layout.get(row["address"], ("",))[0]
                return table == "functions" and target.startswith("ovl_") \
                    and not target.startswith(f"{row['unit']}_")

            chosen = {}  # address -> the one row there that the project means
            for row in sorted(rows, key=lambda r: (other_part(r),
                                                   r["address"] in layout and r["size"] != layout[r["address"]][1],
                                                   r["name"].startswith("ovl_"), r["id"])):
                chosen.setdefault(row["address"], row["id"])
            want = {row["id"]: symbols[row["address"]] for row in rows
                    if row["address"] in symbols and chosen[row["address"]] == row["id"]}
            used = taken | set(symbols.values())
            for row in rows:  # anyone else holding one of those names moves aside
                if row["id"] not in want and row["name"] in used:
                    want[row["id"]] = f"{row['name']}__{row['address']:08X}_{row['id']}"
            changed = [(row["id"], want[row["id"]]) for row in rows
                       if row["id"] in want and want[row["id"]] != row["name"]]
            for rowid, _ in changed:  # out of the way first: two rows can be swapping names
                db.execute(f"UPDATE {table} SET name=? WHERE rowid=?", (f"__dq_{rowid}", rowid))
            for rowid, name in changed:
                db.execute(f"UPDATE {table} SET name=? WHERE rowid=?", (name, rowid))
        known = {r["name"] for r in db.execute("SELECT name FROM symbols WHERE project_id=?", (pid,))}
        for s in manifest.get("symbols") or []:  # names the project gave that the game file does not have
            if s["name"] not in known:
                db.execute("INSERT INTO symbols(project_id,name,address,size,kind) VALUES(?,?,?,?,?)",
                           (pid, s["name"], s["address"], s["size"], s["kind"]))
                known.add(s["name"])
    public_names_only(net, pid, manifest)


def public_names_only(net, pid: int, manifest: dict) -> dict[str, str]:
    """Use only names the project's own tools can resolve: its symbol list, and address names (func_00123450).

    Our import may read more debug names from the disc than the project's save has. Code that used one of those
    would not link for anybody else.
    """
    public = {s["name"] for s in manifest.get("symbols") or []}
    public |= {f["name"] for f in manifest.get("layout") or []}
    mapping = {}
    with net.store.tx() as db:
        held = {r["name"] for r in db.execute("SELECT name FROM symbols WHERE project_id=?", (pid,))}
        for row in db.execute("SELECT rowid AS id, name, address, kind FROM symbols WHERE project_id=?",
                              (pid,)).fetchall():
            if row["name"] in public or AUTO_NAME.match(row["name"]):
                continue
            auto = f"{'func' if row['kind'] == 'func' else 'D'}_{row['address']:08X}"
            mapping[row["name"]] = auto
            if auto in held:
                db.execute("DELETE FROM symbols WHERE rowid=?", (row["id"],))
            else:
                db.execute("UPDATE symbols SET name=? WHERE rowid=?", (auto, row["id"]))
                held.add(auto)
        functions = {r["name"] for r in db.execute("SELECT name FROM functions WHERE project_id=?", (pid,))}
        for row in db.execute("SELECT id, name, vram, asm, seed FROM functions WHERE project_id=?", (pid,)).fetchall():
            name = row["name"]
            if name not in public and not AUTO_NAME.match(name) and f"func_{row['vram']:08X}" not in functions:
                mapping[name] = name = f"func_{row['vram']:08X}"
                functions.add(name)
            asm, seed = (rename(text, mapping) for text in (row["asm"], row["seed"]))
            if (name, asm, seed) != (row["name"], row["asm"], row["seed"]):
                db.execute("UPDATE functions SET name=?, asm=?, seed=? WHERE id=?", (name, asm, seed, row["id"]))
    net._syms.pop(pid, None)
    net._xrefs.pop(pid, None)
    return mapping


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

    configure_project(net, slug, manifest)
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
    headers = manifest.get("headers") or {}
    # A save with no headers is judged with an empty context, including on retry.
    units = headers or {r["unit"]: None for r in net.store.all(
        "SELECT DISTINCT unit FROM context_versions WHERE project_id=?", pid)}
    for unit, file in units.items():
        text = ""
        if headers:
            header = (save / "include" / file).resolve()
            if not header.is_relative_to((save / "include").resolve()) or not header.is_file():
                raise SystemExit("A shared header is missing or unsafe. Check the project save and try again.")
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


def configure_project(net, slug, manifest):
    def configure(cfg):
        cfg["compiler"] = manifest["compiler"]
        cfg["compiler_ranges"] = manifest.get("compiler_ranges") or []
        cfg["instructions"] = manifest.get("instructions") or ""

    net._update_cfg(slug, configure)


def check_settings(manifest, sha1):
    if manifest.get("format") != 1 or manifest.get("platform") != "ps2":
        raise SystemExit("This adapter only reads format-1 PlayStation 2 decompdecomp saves.")
    if manifest["game"]["sha1"] != sha1:
        raise SystemExit("That is not the same game as this save.")
    # Compiler settings are data here, never commands or extra folders to mount.
    wanted = set()
    for entry in [manifest["compiler"], *(manifest.get("compiler_ranges") or [])]:
        extra = set(entry) - {"toolchain", "flags", "timeout", "start", "end"}
        if extra:
            raise SystemExit(f"The save has unsupported compiler settings: {sorted(extra)}")
        tool = entry["toolchain"]
        if not re.fullmatch(r"ee-gcc-[A-Za-z0-9_.-]+", tool):
            raise SystemExit(f"The save asks for an unexpected compiler: {tool}")
        wanted.add(tool)
    for tool in sorted(wanted):
        toolchains.ensure(tool, log=say)


def setup(args):
    save = Path(args.save)
    manifest = json.loads((save / MANIFEST).read_text(encoding="utf-8"))
    home, game = Path(args.home), Path(args.game)
    check_settings(manifest, consoles.identify(game).read_game(game, game.name).info["sha1"])
    net = open_network(home)
    slug = net.import_rom(game, confirmed=True, name=game.name, log=say)
    put_back(net, slug, save, manifest)
    emit({"slug": slug, **totals(net, slug, tracked(home, manifest))})


def sync(args):
    """Take over what the project has matched since the import. The disc is not needed again."""
    save = Path(args.save)
    manifest = json.loads((save / MANIFEST).read_text(encoding="utf-8"))
    check_settings(manifest, args.sha1)
    net = open_network(Path(args.home))
    align_names(net, args.slug, manifest)
    configure_project(net, args.slug, manifest)
    agent, _ = net.local_agent("restored")
    # Only reopen rejected local work between worker pools. refresh restores any upstream credit.
    pid = project(net, args.slug)["id"]
    rejected = json.loads(Path(args.reopen).read_text(encoding="utf-8"))
    with net.store.tx() as db:
        db.executemany("UPDATE functions SET status='open', matched_source=NULL, matched_agent_id=NULL, "
                       "matched_at=NULL WHERE project_id=? AND name=? AND status='matched' AND matched_agent_id IS NOT ?",
                       [(pid, name, agent.id) for name in rejected])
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
    skip = set(json.loads(Path(args.skip).read_text(encoding="utf-8")) if args.skip else [])
    keep = tracked(Path(args.home))
    rows = [r for r in net.store.all(
        "SELECT id, name, vram, size, n_insns, best_score, abandons, unit, asm FROM functions "
        "WHERE project_id=? AND status='open' AND size>8", proj["id"]) if (r["vram"], r["name"]) in keep]
    # Small functions first, and among those of a similar size the closest saved attempt.
    rows = sorted(rows, key=lambda r: (r["abandons"] or 0, r["n_insns"] // 24,
                                       r["best_score"] if r["best_score"] is not None else 10**9, r["n_insns"]))
    candidates = (r for r in rows if r["name"] not in skip and not misfiled(r["name"], r["unit"])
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


def misfiled(name: str, unit: str) -> bool:
    """An overlay's function name sitting on other code: a match there would be filed under the wrong one."""
    return name.startswith("ovl_") and not name.startswith(f"{unit}_")


def hand_in_targets(data):
    """Only credit a name and address that identify one another in both directions."""
    rows = data.get("layout") or []
    names = Counter(f["name"] for f in rows)
    addresses = Counter(f["vram"] for f in rows)
    functions = data.get("functions") or {}
    return {name: (addr, size) for addr, (name, size) in listed(data).items()
            if names[name] == addresses[addr] == 1
            and (name not in functions or functions[name]["vram"] == addr)}


def hand_in_save(save, sha1, proj):
    data = json.loads((save / MANIFEST).read_text(encoding="utf-8"))
    cfg = json.loads(proj["config"])
    if (data.get("format") != 1 or data.get("platform") != "ps2"
            or data["game"]["sha1"] != sha1
            or data["compiler"] != cfg["compiler"]
            or (data.get("compiler_ranges") or []) != (cfg.get("compiler_ranges") or [])):
        raise SystemExit("The project's build settings changed. Nothing was sent. "
                         "Start a new shift to refresh the local import before handing in work.")
    return data


def symbols_current(net, pid, data, obj):
    """EE-GCC writes external names into the object, including references introduced by macros.

    Check the actual names available to the judge. Unrelated renames must not reject the whole batch.
    """
    pinned = {}
    for row in data.get("symbols") or []:
        pinned.setdefault(row["name"], set()).add(row["address"])
    for row in data.get("layout") or []:
        pinned.setdefault(row["name"], set()).add(row["vram"])
    local = {}
    for row in net.store.all("SELECT name, address FROM symbols WHERE project_id=? UNION ALL "
                             "SELECT name, vram FROM functions WHERE project_id=?", pid, pid):
        local.setdefault(row["name"], set()).add(row["address"])
    for name in local.keys() | pinned.keys():
        addresses = pinned.get(name)
        if not addresses and AUTO_NAME.fullmatch(name):
            auto = re.fullmatch(r"(?:func|D)_([0-9A-Fa-f]{8})", name)
            if auto and local[name] == {int(auto[1], 16)}:
                continue
        if addresses and len(addresses) == 1 and local.get(name) == addresses:
            continue
        # Match even a suffix shared with another string in the ELF string table.
        if name.encode() + b"\0" in obj:
            return False
    return True


def hand_in_header(save, manifest, fn):
    headers = manifest.get("headers") or {}
    if not headers:
        return ""
    name = headers.get(fn["unit"] or "")
    if not name or not re.fullmatch(r"[A-Za-z0-9_$.]{1,200}", name) or name == "." or ".." in name:
        raise SystemExit("The project's shared header could not be identified. Nothing was sent. "
                         "Check the project save before trying again.")
    return (save / "include" / name).read_text(encoding="utf-8")


def judge(net, slug, name, source_path: Path, save: Path | None = None, sha1: str = "",
          size: int | None = None) -> tuple[bool, float, str]:
    """(matched, percent, report) for one C file, judged without recording anything."""
    from decompnet import scoring

    proj = project(net, slug)
    if save is not None:
        data = hand_in_save(save, sha1, proj)
        target = hand_in_targets(data).get(name)
        if not target or target[1] != size or not net.store.one(
                "SELECT 1 FROM functions WHERE project_id=? AND name=? AND vram=? AND size=?",
                proj["id"], name, *target):
            return False, 0.0, "The project no longer tracks this target unambiguously."
    fn = net._function(name, slug)
    if save is not None and (fn["name"] != name or (fn["vram"], fn["size"]) != target):
        return False, 0.0, "The local function differs from the project's target."
    if misfiled(name, fn["unit"]):
        # The project's ovl_ names are that overlay's functions. A match of other code at the same address
        # would be filed under the wrong one.
        return False, 0.0, f"{name} names an overlay function, but here it points at other code. Nothing to do."
    source = source_path.read_text(encoding="utf-8")
    context = (hand_in_header(save, data, fn) if save is not None
               else net._context(proj["id"], fn["unit"])["header"])
    result = net._compile(proj, context, source, fn)
    if not result.ok:
        return False, 0.0, "COMPILE ERROR\n" + result.log.strip()[-4000:]
    if save is not None and not symbols_current(net, proj["id"], data, result.obj):
        return False, 0.0, "A symbol used by this function changed in the project's latest code."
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
    if args.command == "verify-save":
        matched, percent, report = judge(net, args.slug, args.name, Path(args.source), Path(args.save),
                                         args.sha1, int(args.size))
    else:
        matched, percent, report = judge(net, args.slug, args.name, Path(args.source))
    if args.command == "try":
        print(report)
        print(f"MATCH {percent:.3f}% for {args.name}")
        return
    emit({"matched": matched, "percent": percent, "report": report[:2000]})


def accept(args):
    """Record a verified match in the app's own database, so it is never handed out again."""
    net = open_network(Path(args.home))
    agent, _ = net.local_agent(args.agent or AGENT)
    fn = net._function(args.name, args.slug)
    with net.store.tx() as db:
        db.execute("DELETE FROM claims WHERE agent_id=? AND function_id=?", (agent.id, fn["id"]))
    result = net.attempt(agent, args.name, Path(args.source).read_text(encoding="utf-8"), args.slug)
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
    targets = hand_in_targets(data)
    by_vram = {info["vram"]: key for key, info in functions.items()}
    todo = []
    for name, size in names.items():
        if name not in targets or targets[name][1] != size:
            raise SystemExit("The target is missing, changed or ambiguous. Nothing was sent. Check the project save.")
        vram, _ = targets[name]
        key = name if name in functions else by_vram.get(vram)
        if key is not None and "matched_by" in functions[key]:
            continue
        if key is not None and key != name:
            del functions[key]
        functions[name] = {"vram": vram, "matched_by": args.who, "readable": False}
        todo.append(name)
    indent = 1 if "\n \"" in original[:200] else 2
    text = json.dumps(data, indent=indent, ensure_ascii="\\u" in original) + "\n"
    encoded = text.encode()
    if len(encoded) > int(args.budget):
        raise SystemExit("The updated save exceeds your disk limit. Nothing was sent. Free space and try again.")
    Path(args.out).write_bytes(encoded)
    emit({"names": todo, "sha256": hashlib.sha256(encoded).hexdigest()})


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)

    def command(name, run, *options):
        p = sub.add_parser(name)
        for option in options:
            p.add_argument(option, required=option not in ("--skip", "--agent"))
        p.set_defaults(run=run)

    command("identify", identify, "--game")
    command("sync", sync, "--home", "--slug", "--save", "--sha1", "--reopen")
    command("setup", setup, "--home", "--save", "--game")
    command("pick", pick, "--home", "--slug", "--work", "--skip", "--agent")
    command("try", check, "--home", "--slug", "--name", "--source")
    command("verify", check, "--home", "--slug", "--name", "--source")
    command("verify-save", check, "--home", "--slug", "--name", "--size", "--source", "--save", "--sha1")
    command("accept", accept, "--home", "--slug", "--name", "--source", "--agent")
    command("give-up", give_up, "--home", "--slug", "--name", "--agent")
    command("manifest", manifest, "--manifest", "--names", "--out", "--who", "--budget")
    args = parser.parse_args()
    args.run(args)


if __name__ == "__main__":
    main()
