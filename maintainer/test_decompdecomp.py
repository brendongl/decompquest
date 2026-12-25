"""Exercise the embedded picker without installing game tools or using disc data."""

import json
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
    "decompnet.rom.symbols": mock.Mock(),
}):
    from app.decompdecomp import dq_dd


class PickTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        home = Path(temp.name)
        self.args = SimpleNamespace(home=home, work=home / "work", slug="game", agent="worker", skip=None)
        self.db = sqlite3.connect(":memory:")
        self.addCleanup(self.db.close)
        self.db.row_factory = sqlite3.Row
        self.db.executescript("""
            CREATE TABLE functions(id INTEGER PRIMARY KEY, project_id, name, vram, n_insns, size DEFAULT 32,
                asm DEFAULT 'jr $31', status DEFAULT 'open', best_score, abandons DEFAULT 0, unit, best_source, seed);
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
            return SimpleNamespace(ok=True, obj=source.replace("VALUE", context.split()[-1]))

        self.net._compile.side_effect = compile_source
        self.net._evaluate.side_effect = lambda fn, proj, obj: (obj, obj == "int first(void) { return 1; }", [])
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
