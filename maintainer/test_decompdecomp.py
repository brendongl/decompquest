"""Exercise the embedded picker without installing game tools or using disc data."""

import json
import re
import sqlite3
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest import mock


class NetworkError(Exception):
    pass


with mock.patch.dict("sys.modules", {
    "decompnet": mock.Mock(),
    "decompnet.network": SimpleNamespace(NetworkError=NetworkError),
    "decompnet.app.engine": mock.Mock(),
    "decompnet.rom.symbols": SimpleNamespace(AUTO_NAME=re.compile(r"(?:func|D)_[0-9A-F]{8}")),
}):
    from app.decompdecomp import dq_dd


class PickTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        home = Path(temp.name)
        self.args = SimpleNamespace(home=home, work=home / "work", slug="game", agent="worker", skip=None, size=32)
        self.db = sqlite3.connect(":memory:")
        self.addCleanup(self.db.close)
        self.db.row_factory = sqlite3.Row
        self.db.executescript("""
            CREATE TABLE functions(id INTEGER PRIMARY KEY, project_id, name, vram, n_insns, size DEFAULT 32,
                asm DEFAULT 'jr $31', status DEFAULT 'open', best_score, abandons DEFAULT 0, unit, best_source, seed,
                matched_source, matched_agent_id, matched_at, best_agent_id);
            CREATE TABLE symbols(project_id, name, address, size, kind);
            CREATE TABLE context_versions(project_id,version,header,agent_id,message,created_at,unit);
            CREATE TABLE claims(function_id INTEGER PRIMARY KEY, agent_id);
            CREATE TABLE knowledge(id, project_id, status, text);
            INSERT INTO functions(id, project_id, name, vram, n_insns) VALUES
                (1, 1, 'first', 10, 3), (2, 1, 'next', 20, 4), (3, 1, 'last', 30, 5),
                (4, 2, 'first', 10, 3);
            INSERT INTO claims VALUES (4, 1);
        """)
        (home / "tracked.json").write_text(json.dumps([[10, "first"], [20, "next"], [30, "last"]]))
        self.worker, self.other = SimpleNamespace(id=1), SimpleNamespace(id=2)
        self.net = mock.Mock()
        self.net.store.tx.return_value = self.db
        self.net.store.all.side_effect = lambda sql, *args: self.db.execute(sql, args).fetchall()
        self.net.store.one.side_effect = lambda sql, *args: self.db.execute(sql, args).fetchone()
        self.net._project.return_value = {"id": 1, "config": "{}"}
        self.net._context.return_value = {"header": ""}
        self.net.local_agent.return_value = self.worker, None
        self.net.claim.side_effect = self.claim
        self.enterContext(mock.patch.object(dq_dd, "open_network", return_value=self.net))
        self.emit = self.enterContext(mock.patch.object(dq_dd, "emit"))

    def claim(self, agent, slug, name):
        self.assertEqual(slug, "game")
        try:
            with self.db:
                self.db.execute("INSERT INTO claims SELECT id, ? FROM functions WHERE project_id=1 AND name=?",
                                (agent.id, name))
        except sqlite3.IntegrityError as error:
            raise NetworkError("busy") from error
        return "brief for " + name

    def claims(self):
        return dict(self.db.execute("SELECT function_id, agent_id FROM claims"))

    def test_hand_in_uses_upstream_header_and_refuses_stale_compiler(self):
        save = self.args.home / "upstream"
        (save / "include").mkdir(parents=True)
        header = save / "include" / "shared.h"
        compiler = {"toolchain": "ee-gcc-test", "flags": ["-O2"]}
        manifest = {"format": 1, "platform": "ps2", "game": {"sha1": "game"}, "compiler": compiler,
                    "headers": {"main": "shared.h"}, "layout": [{"vram": 10, "size": 32, "name": "first"}]}
        path = save / dq_dd.MANIFEST
        path.write_text(json.dumps(manifest))
        self.args.command, self.args.save, self.args.sha1 = "verify-save", save, "game"
        self.args.name, self.args.source = "first", self.args.home / "attempt.c"
        self.args.source.write_text("int first(void) { return VALUE; }")
        self.net._project.return_value["config"] = json.dumps({"compiler": compiler})
        self.net._function.return_value = dict(manifest["layout"][0], unit="main")
        self.net._context.return_value = {"header": "#define VALUE 1"}

        def compile_source(proj, context, source, fn):
            return SimpleNamespace(ok=True, obj=source.replace("VALUE", context.split()[-1]).encode())

        self.net._compile.side_effect = compile_source
        self.net._evaluate.side_effect = lambda fn, proj, obj: (obj, obj == b"int first(void) { return 1; }", [])
        scoring = mock.Mock()
        scoring.diff.return_value = SimpleNamespace(percent=75, render=lambda: "different constant")
        with mock.patch.dict("sys.modules", {"decompnet": SimpleNamespace(scoring=scoring)}):
            header.write_text("#define VALUE 1")
            dq_dd.check(self.args)
            self.assertTrue(self.emit.call_args.args[0]["matched"])
            header.write_text("#define VALUE 2")
            dq_dd.check(self.args)
            self.assertFalse(self.emit.call_args.args[0]["matched"])
            self.net._context.assert_not_called()
            for change in ({"compiler": dict(compiler, flags=["-O0"])}, {"compiler_ranges": [compiler]}):
                path.write_text(json.dumps({**manifest, **change}))
                with self.assertRaisesRegex(SystemExit, "Nothing was sent"):
                    dq_dd.check(self.args)
            self.assertEqual(self.net._compile.call_count, 2)

    def hand_in_fixture(self):
        args = self.args
        args.command, args.save, args.sha1 = "verify-save", args.home / "save", "game"
        (args.save / "include").mkdir(parents=True)
        args.name, args.source = "first", args.home / "attempt.c"
        args.source.write_text("int first(void) { return VALUE; }")
        args.manifest = args.save / dq_dd.MANIFEST
        args.names, args.out, args.who, args.budget = args.home / "names", args.home / "out", "tester", 4096
        args.names.write_text('{"first":32}')
        args.reopen = args.home / "reopen"
        args.reopen.write_text('["first"]')
        compiler = {"toolchain": "ee-gcc-test", "flags": ["-O2"]}
        proj = self.net._project.return_value
        proj["config"] = json.dumps({"compiler": compiler})

        def configure(slug, change):
            config = json.loads(proj["config"])
            change(config)
            proj["config"] = json.dumps(config)

        self.net._update_cfg.side_effect = configure
        self.db.execute("UPDATE functions SET unit='main' WHERE project_id=1")
        self.net._function.side_effect = lambda name, slug: self.db.execute(
            "SELECT * FROM functions WHERE project_id=1 AND name=?", (name,)).fetchone()
        self.net._compile.return_value = SimpleNamespace(ok=True, obj=b"\0first\0")
        self.net._evaluate.return_value = (b"candidate", True, [])
        self.enterContext(mock.patch.dict("sys.modules", {"decompnet": SimpleNamespace(scoring=mock.Mock())}))
        return {"format": 1, "game": {"sha1": "game"}, "platform": "ps2", "compiler": compiler,
                "layout": [{"vram": 10, "size": 32, "name": "first"}, {"vram": 20, "size": 32, "name": "next"}],
                "functions": {}}

    def test_obsolete_and_ambiguous_targets_do_not_block_valid_work(self):
        data = self.hand_in_fixture()
        first, second = data["layout"]
        for rows, aside in (([], []), ([dict(first, name="renamed")], []), ([dict(first, size=64)], []),
                            ([first], [first]), ([first, dict(first, vram=30)], [])):
            with self.subTest(rows=rows, aside=aside):
                self.args.manifest.write_text(json.dumps(dict(data, layout=rows + [second], set_aside=aside)))
                for name in ("first", "next"):
                    self.args.name = name
                    self.net._compile.return_value.obj = b"\0" + name.encode() + b"\0"
                    dq_dd.check(self.args)
                    self.assertEqual(self.emit.call_args.args[0]["matched"], name == "next")
                with self.assertRaisesRegex(SystemExit, "ambiguous"):
                    dq_dd.manifest(self.args)
                self.assertFalse(self.args.out.exists())
        self.assertEqual(self.net._compile.call_count, 5)

    def test_changed_or_removed_external_symbol_is_not_judged_with_stale_mapping(self):
        data = self.hand_in_fixture()
        symbol = {"name": "shared", "address": 40, "size": 4, "kind": "data"}
        self.db.execute("INSERT INTO symbols VALUES(1,'shared',40,4,'data')")
        self.net._compile.return_value.obj = b"\0first\0shared\0"
        for symbols in ([symbol], [dict(symbol, address=44)], [], [dict(symbol, name="renamed")]):
            self.args.manifest.write_text(json.dumps(dict(data, symbols=symbols)))
            dq_dd.check(self.args)
            self.assertEqual(self.emit.call_args.args[0]["matched"], symbols == [symbol])
        self.net._evaluate.assert_called_once()
        self.args.manifest.write_text(json.dumps(dict(data, symbols=[dict(symbol, address=44)])))
        dq_dd.sync(self.args)
        self.assertEqual(self.db.execute("SELECT address FROM symbols WHERE name='shared'").fetchone()[0], 44)
        dq_dd.check(self.args)
        self.assertTrue(self.emit.call_args.args[0]["matched"])
        self.assertEqual(self.net._evaluate.call_count, 2)

    def test_sync_validates_new_compilers_and_rechecks_pending_source(self):
        data = self.hand_in_fixture()
        data["compiler"]["flags"] = ["-O0"]
        data["compiler_ranges"] = [{"toolchain": "ee-gcc-other", "start": 10, "end": 20}]
        self.args.manifest.write_text(json.dumps(data))
        with self.assertRaisesRegex(SystemExit, "Nothing was sent"):
            dq_dd.check(self.args)
        self.net._compile.assert_not_called()
        for change in ({"game": {"sha1": "wrong"}}, {"compiler": {"toolchain": "unreviewed"}},
                       {"compiler_ranges": [dict(data["compiler"], mount="/")]}):
            self.args.manifest.write_text(json.dumps({**data, **change}))
            with self.assertRaises(SystemExit):
                dq_dd.sync(self.args)
        self.net._update_cfg.assert_not_called()
        self.args.manifest.write_text(json.dumps(data))
        dq_dd.sync(self.args)
        dq_dd.check(self.args)
        self.assertTrue(self.emit.call_args.args[0]["matched"])
        config = json.loads(self.net._compile.call_args.args[0]["config"])
        for key in ("compiler", "compiler_ranges"):
            self.assertEqual(config[key], data[key])

    def test_sync_reopens_rejected_local_match_for_pick_with_new_header(self):
        data = self.hand_in_fixture()
        data["headers"] = {"main": "shared.h"}
        self.args.manifest.write_text(json.dumps(data))
        (self.args.save / "include" / "shared.h").write_text("#define VALUE 2")
        self.db.execute("UPDATE functions SET status='matched', matched_source='old', matched_agent_id=2")
        self.net._compile.return_value = SimpleNamespace(ok=False, log="changed header")
        dq_dd.check(self.args)
        self.assertFalse(self.emit.call_args.args[0]["matched"])
        self.net._next_version.return_value = 1
        self.net._context.side_effect = lambda pid, unit: {"header": self.db.execute(
            "SELECT COALESCE((SELECT header FROM context_versions WHERE project_id=? AND unit=? "
            "ORDER BY rowid DESC LIMIT 1), '')",
            (pid, unit)).fetchone()[0]}
        dq_dd.sync(self.args)
        dq_dd.pick(self.args)
        self.assertEqual(self.emit.call_args.args[0]["name"], "first")
        self.assertEqual((self.args.work / "context.h").read_text(), "#define VALUE 2")
        self.assertEqual(list(map(tuple, self.db.execute("SELECT id, status FROM functions ORDER BY id"))),
                         [(1, "open"), (2, "matched"), (3, "matched"), (4, "matched")])
        self.args.manifest.write_text(json.dumps(dict(data, headers={})))
        dq_dd.sync(self.args)
        self.assertEqual(self.net._context(1, "main")["header"], "")

    def test_manifest_checks_encoded_size_before_writing(self):
        data = self.hand_in_fixture()
        self.args.manifest.write_text(json.dumps(data))
        self.args.budget = len(self.args.manifest.read_bytes())
        with self.assertRaisesRegex(SystemExit, "disk limit"):
            dq_dd.manifest(self.args)
        self.assertFalse(self.args.out.exists())
        self.args.budget = 4096
        dq_dd.manifest(self.args)
        self.assertEqual(json.loads(self.args.out.read_text())["functions"]["first"]["vram"], 10)

    def test_empty_and_filtered_preserve_claims(self):
        self.claim(self.worker, "game", "first")
        for sql in ("UPDATE functions SET asm='nop'", "UPDATE functions SET status='matched'"):
            self.db.execute(sql)
            dq_dd.pick(self.args)
            self.emit.assert_called_with({"name": ""})
            self.assertEqual(self.claims(), {1: 1, 4: 1})
        self.net.local_agent.assert_not_called()
        self.net.claim.assert_not_called()

    def test_held_first_then_free_stops_scanning_and_only_cleans_this_worker_and_project(self):
        self.claim(self.other, "game", "first")
        self.claim(self.worker, "game", "last")
        with mock.patch.object(dq_dd, "fragment", wraps=dq_dd.fragment) as fragment:
            dq_dd.pick(self.args)
        self.assertEqual(fragment.call_count, 2)
        self.assertEqual(self.emit.call_args.args[0]["name"], "next")
        self.assertEqual((self.args.work / "brief.md").read_text(), "brief for next")
        self.assertEqual(self.claims(), {1: 2, 2: 1, 4: 1})

    def test_all_held(self):
        for name in ("first", "next", "last"):
            self.claim(self.other, "game", name)
        dq_dd.pick(self.args)
        self.emit.assert_called_once_with({"name": ""})
        self.assertEqual(self.claims(), {1: 2, 2: 2, 3: 2, 4: 1})
        self.assertFalse(self.args.work.exists())

    def test_finishing_work_releases_only_the_named_function(self):
        self.args.name = "first"
        self.args.source = self.args.home / "attempt.c"
        self.args.source.write_text("")
        self.net._function.return_value = {"id": 1, "status": "open"}
        self.net.attempt.return_value = {"matched": False}
        for finish in (dq_dd.accept, dq_dd.give_up):
            with self.subTest(finish=finish):
                self.claim(self.worker, "game", "first")
                finish(self.args)
                self.assertEqual(self.claims(), {4: 1})

    def test_unrelated_error_propagates_even_with_old_contention_wording(self):
        self.net.claim.side_effect = NetworkError("a different resource is claimed by another process")
        with self.assertRaises(NetworkError):
            dq_dd.pick(self.args)
        self.net.claim.assert_called_once_with(self.worker, "game", "first")
        self.emit.assert_not_called()
