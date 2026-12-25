"""Exercise the embedded picker without installing game tools or using disc data."""

import io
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
            CREATE TABLE knowledge(id INTEGER PRIMARY KEY, project_id, status, text, created_at, decided_at);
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

    def test_only_a_matching_attempt_adds_a_lesson_to_the_next_pick(self):
        source = self.args.home / "attempt.c"
        source.write_text("")
        argv = ["dq_dd.py", "accept", "--home", str(self.args.home), "--slug", "game",
                "--agent", "worker", "--name", "first", "--source", str(source)]
        # An already-matched function alone must not qualify this attempt.
        self.net._function.return_value = {"id": 1, "status": "matched"}
        self.db.execute("INSERT INTO knowledge(project_id, status, text) VALUES (1, 'accepted', 'From save')")
        for matched, raw in [(False, b"Discard me"), (True, b"From save"), (True, b" Signed  shift\r\n"),
                             (True, b"Signed shift"), (True, b"Shift")]:
            self.net.attempt.return_value = {"matched": matched}
            with mock.patch("sys.argv", argv), mock.patch("sys.stdin", buffer=io.BytesIO(raw)):
                dq_dd.main()
        dq_dd.pick(self.args)
        notes = (self.args.work / "knowledge.md").read_text()
        self.assertEqual([line for line in notes.splitlines() if line.startswith("- ")],
                         ["- From save", "- [Worker observation] Signed shift", "- [Worker observation] Shift"])

    def test_imported_lesson_deduplicates_without_changing_its_spacing(self):
        imported = "  Signed  shift "
        self.db.execute("INSERT INTO knowledge(project_id, status, text) VALUES (1, 'accepted', ?)", (imported,))
        dq_dd.record_lesson(self.net, 1, b"Signed shift")
        self.assertEqual([row["text"] for row in self.db.execute("SELECT text FROM knowledge")], [imported])

    def test_lesson_limit_is_per_project_and_preserves_imported_notes(self):
        self.assertEqual(dq_dd.LESSON_LIMIT, 64)
        self.db.execute("INSERT INTO knowledge(project_id, status, text) VALUES (1, 'accepted', 'From save')")
        for i in range(dq_dd.LESSON_LIMIT + 1):
            dq_dd.record_lesson(self.net, 1, f"Observation {i}".encode())
        dq_dd.record_lesson(self.net, 2, b"Observation 0")
        rows = self.db.execute("SELECT project_id, text FROM knowledge ORDER BY id").fetchall()
        self.assertEqual(len(rows), dq_dd.LESSON_LIMIT + 2)
        self.assertEqual(tuple(rows[0]), (1, "From save"))
        self.assertEqual(tuple(rows[-1]), (2, "[Worker observation] Observation 0"))

    def test_lesson_must_be_one_short_printable_line(self):
        for raw in (b"", b"  \n", b"one\ntwo", b"hidden\x00", b"\xff", b"\x1b[31m", b"x" * 401):
            dq_dd.record_lesson(self.net, 1, raw)
        dq_dd.record_lesson(self.net, 1, b"x" * 400)
        self.assertEqual([row["text"] for row in self.db.execute("SELECT text FROM knowledge")],
                         [dq_dd.LESSON_PREFIX + "x" * 400])

    def test_unrelated_error_propagates_even_with_old_contention_wording(self):
        self.net.claim.side_effect = NetworkError("a different resource is claimed by another process")
        with self.assertRaises(NetworkError):
            dq_dd.pick(self.args)
        self.net.claim.assert_called_once_with(self.worker, "game", "first")
        self.emit.assert_not_called()
