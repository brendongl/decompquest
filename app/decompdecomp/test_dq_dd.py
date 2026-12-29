import json
import re
import sqlite3
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch


# The adapter's database operations don't need a game, compiler or decompnet installation.
with patch.dict(sys.modules, {
    "decompnet": SimpleNamespace(consoles=None, toolchains=None),
    "decompnet.app.engine": SimpleNamespace(RomNetwork=object),
    "decompnet.network": SimpleNamespace(NetworkError=type("NetworkError", (Exception,), {})),
    "decompnet.rom.symbols": SimpleNamespace(AUTO_NAME=re.compile(r"(?:func|D)_[0-9A-F]{8}$")),
}):
    if __package__:
        from . import dq_dd
    else:
        import dq_dd


class OverlayNamesTest(unittest.TestCase):
    def setUp(self):
        db = self.db = sqlite3.connect(":memory:")
        self.addCleanup(db.close)
        db.row_factory = sqlite3.Row
        db.executescript("""
            CREATE TABLE functions (
                id INTEGER PRIMARY KEY, project_id, name, unit, vram, size, status, matched_source,
                matched_agent_id, matched_at, best_score, best_source, best_agent_id, asm DEFAULT 'jr $31', seed,
                n_insns DEFAULT 8, abandons DEFAULT 0,
                UNIQUE(project_id, name)
            );
            CREATE TABLE symbols (project_id, name, address, size, kind, UNIQUE(project_id, name));
            CREATE TABLE notes (project_id, function_id, agent_id, text, created_at);
            CREATE TABLE claims (agent_id, function_id);
            CREATE TABLE knowledge (id, project_id, text, status);
            INSERT INTO functions (id, project_id, name, unit, vram, size, status, matched_source,
                                   best_score, best_source) VALUES
                (1, 1, 'ovl_X_draw', 'main', 4096, 32, 'open', NULL, 7, 'main attempt'),
                (2, 1, 'draw', 'ovl_X', 4096, 32, 'matched', 'overlay match', NULL, NULL);
        """)
        store = SimpleNamespace(tx=lambda: db, all=lambda sql, *args: db.execute(sql, args),
                                one=lambda sql, *args: db.execute(sql, args).fetchone())
        self.net = SimpleNamespace(store=store, _project=lambda slug: {"id": 1, "config": "{}"}, _syms={}, _xrefs={},
                                   claim=lambda agent, slug, name: name, _context=lambda pid, unit: {"header": unit},
                                   local_agent=lambda name: (SimpleNamespace(id=1), None))
        self.overlay = {"name": "ovl_X_draw", "vram": 4096, "size": 32}

    def sync(self, manifest):
        with tempfile.TemporaryDirectory() as home, patch.object(dq_dd, "open_network", return_value=self.net), \
                patch.object(dq_dd, "emit") as emit:
            (Path(home) / dq_dd.MANIFEST).write_text(json.dumps(manifest))
            dq_dd.sync(SimpleNamespace(home=home, save=home, slug="game"))
            return emit.call_args.args[0]

    def assert_repaired_work(self):
        rows = self.db.execute("SELECT id, name, status, matched_source, best_score, best_source "
                               "FROM functions ORDER BY id")
        self.assertEqual([tuple(r) for r in rows], [
            (1, "draw", "open", None, 7, "main attempt"),
            (2, "ovl_X_draw", "matched", "overlay match", None, None),
        ])

    def test_sync_preserves_both_functions_and_their_work(self):
        manifest = {"layout": [self.overlay, {"name": "draw", "vram": 4096, "size": 32}],
                    "functions": {"ovl_X_draw": {"vram": 4096, "matched_by": "restored"}}}
        with tempfile.TemporaryDirectory() as home, patch.object(dq_dd, "open_network", return_value=self.net), \
                patch.object(dq_dd, "emit") as emit:
            (Path(home) / dq_dd.MANIFEST).write_text(json.dumps(manifest))
            for _ in range(2):
                dq_dd.sync(SimpleNamespace(home=home, save=home, slug="game"))
                self.assert_repaired_work()
                self.assertEqual(dq_dd.tracked(Path(home)), {(4096, "draw"), (4096, "ovl_X_draw")})
                self.assertEqual(emit.call_args.args[0]["open"], 1)
                self.assertEqual(emit.call_args.args[0]["matched"], 1)

    def test_import_uses_main_symbol_and_requires_the_right_overlay(self):
        manifest = {"format": 1, "platform": "ps2", "compiler": {"toolchain": "ee-gcc-test"},
                    "game": {"sha1": "fixture"}, "layout": [self.overlay],
                    "symbols": [{"name": "draw", "address": 4096, "size": 32, "kind": "func"}]}
        self.net.import_rom = lambda *args, **kwargs: "game"
        self.net.apply_remote_layout = lambda slug, layout, symbols: None
        self.net._update_cfg = lambda slug, configure: configure({})
        with tempfile.TemporaryDirectory() as home, patch.object(dq_dd, "open_network", return_value=self.net), \
                patch.object(dq_dd, "consoles") as consoles, patch.object(dq_dd, "toolchains"), \
                patch.object(dq_dd, "emit") as emit:
            consoles.identify.return_value.read_game.return_value.info = manifest["game"]
            (Path(home) / dq_dd.MANIFEST).write_text(json.dumps(manifest))
            dq_dd.setup(SimpleNamespace(home=home, save=home, game="fixture.iso"))
            self.assert_repaired_work()
            self.assertEqual(dq_dd.tracked(Path(home)), {(4096, "ovl_X_draw")})
            self.assertEqual(emit.call_args.args[0]["matched"], 1)
            self.assertEqual(emit.call_args.args[0]["total"], 1)
        self.assertEqual(dict(self.db.execute("SELECT unit, name FROM functions")),
                         {"main": "draw", "ovl_X": "ovl_X_draw"})
        self.db.execute("UPDATE functions SET unit='ovl_Y' WHERE id=2")
        dq_dd.align_names(self.net, "game", manifest)
        self.assertEqual(dict(self.db.execute("SELECT unit, name FROM functions")),
                         {"main": "draw", "ovl_Y": "func_00001000"})

    def test_sync_relocates_imported_overlay_without_tracking_it(self):
        manifest = {"layout": [{"name": "draw", "vram": 4096, "size": 32}]}
        self.db.execute("UPDATE functions SET seed='ovl_X_draw();' WHERE id=1")
        with tempfile.TemporaryDirectory() as home, patch.object(dq_dd, "open_network", return_value=self.net), \
                patch.object(dq_dd, "emit") as emit:
            (Path(home) / dq_dd.MANIFEST).write_text(json.dumps(manifest))
            for _ in range(2):
                dq_dd.sync(SimpleNamespace(home=home, save=home, slug="game"))
                self.assert_repaired_work()
                self.assertEqual(dq_dd.tracked(Path(home)), {(4096, "draw")})
                self.assertEqual(emit.call_args.args[0]["open"], 1)
                self.assertEqual(emit.call_args.args[0]["matched"], 0)
                self.assertEqual(self.db.execute("SELECT seed FROM functions WHERE id=1").fetchone()[0],
                                 "func_00001000();")

    def test_missing_main_does_not_claim_an_unrelated_overlay_match(self):
        self.db.execute("DELETE FROM functions WHERE id=1")
        self.db.execute("UPDATE functions SET unit='ovl_Y', name='ovl_Y_other' WHERE id=2")
        manifest = {"layout": [{"name": "draw", "vram": 4096, "size": 32}]}
        dq_dd.align_names(self.net, "game", manifest)
        row = self.db.execute("SELECT id, name, status, matched_source FROM functions").fetchone()
        self.assertEqual(tuple(row), (2, "ovl_Y_other", "matched", "overlay match"))
        self.assertEqual(dq_dd.totals(self.net, "game", dq_dd.listed(manifest))["total"], 0)

    def test_imported_name_does_not_displace_a_correctly_named_overlay(self):
        self.db.execute("UPDATE functions SET name='ovl_X_other' WHERE id=2")
        self.db.execute("UPDATE functions SET seed='ovl_X_draw();', asm='jal ovl_X_draw' WHERE id=1")
        for _ in range(2):
            self.sync({"layout": [{"name": "draw", "vram": 4096, "size": 32}]})
            self.assertEqual(dict(self.db.execute("SELECT id, name FROM functions")),
                             {1: "draw", 2: "ovl_X_other"})
            refs = self.db.execute("SELECT seed, asm FROM functions WHERE id=1").fetchone()
            self.assertEqual(tuple(refs), ("func_00001000();", "jal func_00001000"))

    def test_sync_rewrites_displaced_private_name_without_symbol(self):
        self.db.execute("UPDATE functions SET name='PrivateDraw' WHERE id=2")
        self.db.execute("UPDATE functions SET seed='PrivateDraw();', asm='/* 0000 */ jal PrivateDraw' WHERE id=1")
        for _ in range(2):
            self.sync({"layout": [self.overlay, {**self.overlay, "name": "draw"}]})
            self.assert_repaired_work()
            refs = self.db.execute("SELECT seed, asm FROM functions WHERE id=1").fetchone()
            self.assertEqual(tuple(refs), ("ovl_X_draw();", "/* 0000 */ jal ovl_X_draw"))

    def test_private_overlay_alias_does_not_call_the_main_function(self):
        self.db.execute("UPDATE functions SET name='PrivateDraw' WHERE id=2")
        self.db.execute("UPDATE functions SET seed='ovl_X_draw(); PrivateDraw();', asm='jal ovl_X_draw' WHERE id=1")
        manifest = {"layout": [{**self.overlay, "name": "func_00001000"}],
                    "symbols": [{"name": "func_00001000__2", "address": 8192, "size": 32, "kind": "func"}]}
        for _ in range(2):
            self.sync(manifest)
            self.assertEqual(dict(self.db.execute("SELECT id, name FROM functions")),
                             {1: "func_00001000", 2: "ovl_X_draw"})
            refs = self.db.execute("SELECT seed, asm FROM functions WHERE id=1").fetchone()
            self.assertEqual(tuple(refs), ("func_00001000__3(); func_00001000__3();", "jal func_00001000__3"))

    def test_unprefixed_exact_layout_match_on_overlay_stays_tracked(self):
        self.db.execute("DELETE FROM functions WHERE id=1")
        self.db.execute("UPDATE functions SET name='func_00001000' WHERE id=2")
        for _ in range(2):
            result = self.sync({"layout": [{**self.overlay, "name": "func_00001000"}]})
            self.assertEqual((result["total"], result["matched"]), (1, 1))
            row = self.db.execute("SELECT name, unit, matched_source FROM functions").fetchone()
            self.assertEqual(tuple(row), ("func_00001000", "ovl_X", "overlay match"))

    def test_longest_overlay_unit_wins_in_either_order(self):
        short = {**self.overlay, "name": "ovl_X_other"}
        long = {**self.overlay, "name": "ovl_X_Y_draw"}
        for short_id, long_id in [(2, 3), (3, 2)]:
            for layout in [[long, short], [short, long]]:
                with self.subTest(short_id=short_id, layout=layout):
                    self.db.execute("DELETE FROM functions WHERE id != 1")
                    self.db.execute("UPDATE functions SET name='ovl_X_Y_draw' WHERE id=1")
                    self.db.executemany("INSERT INTO functions (id, project_id, name, unit, vram, size, status, "
                                        "matched_source) VALUES (?, 1, ?, ?, 4096, 32, ?, ?)", [
                        (short_id, "ovl_X_other", "ovl_X", "matched", "short match"),
                        (long_id, "draw", "ovl_X_Y", "open", None)])
                    for _ in range(2):
                        self.sync({"layout": layout + [{**self.overlay, "name": "draw"}]})
                        rows = self.db.execute("SELECT unit, name, matched_source FROM functions ORDER BY unit")
                        self.assertEqual([tuple(r) for r in rows], [
                            ("main", "draw", None), ("ovl_X", "ovl_X_other", "short match"),
                            ("ovl_X_Y", "ovl_X_Y_draw", None)])

    def test_size_beats_lower_id_and_existing_name(self):
        self.db.execute("UPDATE functions SET unit='ovl_X', size=16 WHERE id=1")
        manifest = {"layout": [self.overlay, {"name": "ovl_X_small", "vram": 4096, "size": 16}]}
        for _ in range(2):
            self.sync(manifest)
            rows = self.db.execute("SELECT id, name, size, status, matched_source, best_score, best_source "
                                   "FROM functions ORDER BY id")
            self.assertEqual([tuple(r) for r in rows], [
                (1, "ovl_X_small", 16, "open", None, 7, "main attempt"),
                (2, "ovl_X_draw", 32, "matched", "overlay match", None, None)])

    def test_pick_after_import_and_repeated_sync(self):
        self.db.execute("INSERT INTO functions (id, project_id, name, unit, vram, size, status) "
                        "VALUES (3, 1, 'ovl_Y_other', 'ovl_Y', 4096, 32, 'open')")
        manifest = {"format": 1, "platform": "ps2", "compiler": {"toolchain": "ee-gcc-test"},
                    "game": {"sha1": "fixture"}, "layout": [self.overlay, {**self.overlay, "name": "draw"}]}
        self.net.import_rom = lambda *args, **kwargs: "game"
        self.net.apply_remote_layout = lambda slug, layout, symbols: None
        self.net._update_cfg = lambda slug, configure: configure({})
        with tempfile.TemporaryDirectory() as home, patch.object(dq_dd, "open_network", return_value=self.net), \
                patch.object(dq_dd, "consoles") as consoles, patch.object(dq_dd, "toolchains"), \
                patch.object(dq_dd, "emit") as emit:
            consoles.identify.return_value.read_game.return_value.info = manifest["game"]
            (Path(home) / dq_dd.MANIFEST).write_text(json.dumps(manifest))
            skip = Path(home) / "skip.json"
            skip.write_text(json.dumps(["draw"]))
            args = SimpleNamespace(home=home, save=home, game="fixture.iso", slug="game",
                                   work=Path(home) / "work", agent=None, skip=None)
            for update in (dq_dd.setup, dq_dd.sync, dq_dd.sync):
                update(args)
                args.skip = None
                dq_dd.pick(args)
                self.assertEqual(emit.call_args.args[0], {"name": "draw", "unit": "main", "vram": 4096, "size": 32})
                self.assertEqual((args.work / "attempt.c").read_text(), "main attempt")
                args.skip = skip
                dq_dd.pick(args)
                self.assertEqual(emit.call_args.args[0], {"name": ""})

    def test_fallback_skips_occupied_address_and_suffixed_names(self):
        self.db.execute("UPDATE functions SET unit='ovl_Y', name='func_00001000' WHERE id=2")
        self.db.execute("INSERT INTO functions (id, project_id, name, unit, vram, size) "
                        "VALUES (3, 1, 'func_00001000__1', 'ovl_Z', 4096, 32)")
        dq_dd.align_names(self.net, "game", {"layout": [self.overlay]})
        names = dict(self.db.execute("SELECT id, name FROM functions"))
        self.assertEqual(names[2], "func_00001000")
        self.assertEqual(names[3], "func_00001000__1")
        self.assertTrue(names[1].startswith("func_00001000__"))
        self.assertEqual(len(set(names.values())), 3)

    def test_overlay_only_layout_frees_the_address_name_without_tracking_extra_code(self):
        self.db.execute("UPDATE functions SET name='func_00001000' WHERE id=2")
        manifest = {"layout": [self.overlay]}
        dq_dd.align_names(self.net, "game", manifest)
        self.assertEqual(dict(self.db.execute("SELECT unit, name FROM functions")),
                         {"main": "func_00001000", "ovl_X": "ovl_X_draw"})
        self.assertEqual(dq_dd.listed(manifest), {(4096, "ovl_X_draw")})
        self.assertEqual(dq_dd.listed({**manifest, "set_aside": [{"vram": 4096}]}), set())
