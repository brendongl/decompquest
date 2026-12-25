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
                matched_agent_id, matched_at, best_score, best_source, best_agent_id, asm, seed,
                UNIQUE(project_id, name)
            );
            CREATE TABLE symbols (project_id, name, address, size, kind, UNIQUE(project_id, name));
            INSERT INTO functions (id, project_id, name, unit, vram, size, status, matched_source,
                                   best_score, best_source) VALUES
                (1, 1, 'ovl_X_draw', 'main', 4096, 32, 'open', NULL, 7, 'main attempt'),
                (2, 1, 'draw', 'ovl_X', 4096, 32, 'matched', 'overlay match', NULL, NULL);
        """)
        store = SimpleNamespace(tx=lambda: db, all=lambda sql, *args: db.execute(sql, args))
        self.net = SimpleNamespace(store=store, _project=lambda slug: {"id": 1}, _syms={}, _xrefs={},
                                   local_agent=lambda name: (SimpleNamespace(id=1), None))
        self.overlay = {"name": "ovl_X_draw", "vram": 4096, "size": 32}

    def test_sync_preserves_both_functions_and_their_work(self):
        manifest = {"layout": [self.overlay, {"name": "draw", "vram": 4096, "size": 32}],
                    "functions": {"ovl_X_draw": {"vram": 4096, "matched_by": "restored"}}}
        with tempfile.TemporaryDirectory() as home, patch.object(dq_dd, "open_network", return_value=self.net), \
                patch.object(dq_dd, "emit") as emit:
            (Path(home) / dq_dd.MANIFEST).write_text(json.dumps(manifest))
            for _ in range(2):
                dq_dd.sync(SimpleNamespace(home=home, save=home, slug="game"))
                rows = self.db.execute("SELECT id, name, status, matched_source, best_score, best_source "
                                       "FROM functions ORDER BY id")
                self.assertEqual([tuple(r) for r in rows], [
                    (1, "draw", "open", None, 7, "main attempt"),
                    (2, "ovl_X_draw", "matched", "overlay match", None, None),
                ])
                self.assertEqual(dq_dd.tracked(Path(home)), {(4096, "draw"), (4096, "ovl_X_draw")})
                self.assertEqual(emit.call_args.args[0]["open"], 1)
                self.assertEqual(emit.call_args.args[0]["matched"], 1)

    def test_import_uses_main_symbol_and_requires_the_right_overlay(self):
        manifest = {"layout": [self.overlay],
                    "symbols": [{"name": "draw", "address": 4096, "size": 32, "kind": "func"}]}
        dq_dd.align_names(self.net, "game", manifest)
        self.assertEqual(dict(self.db.execute("SELECT unit, name FROM functions")),
                         {"main": "draw", "ovl_X": "ovl_X_draw"})
        self.db.execute("UPDATE functions SET unit='ovl_Y' WHERE id=2")
        dq_dd.align_names(self.net, "game", manifest)
        self.assertEqual(dict(self.db.execute("SELECT unit, name FROM functions")),
                         {"main": "draw", "ovl_Y": "func_00001000"})

    def test_overlay_only_layout_frees_the_address_name_without_tracking_extra_code(self):
        self.db.execute("UPDATE functions SET name='func_00001000' WHERE id=2")
        manifest = {"layout": [self.overlay]}
        dq_dd.align_names(self.net, "game", manifest)
        self.assertEqual(dict(self.db.execute("SELECT unit, name FROM functions")),
                         {"main": "func_00001000", "ovl_X": "ovl_X_draw"})
        self.assertEqual(dq_dd.listed(manifest), {(4096, "ovl_X_draw")})
        self.assertEqual(dq_dd.listed({**manifest, "set_aside": [{"vram": 4096}]}), set())
