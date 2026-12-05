"""Tests of Cursor.copy() and the Copy object."""
from __future__ import annotations

import datetime
import decimal
import threading
from typing import Any
from unittest import mock

import stuntgres
from stuntgres import _copygen
from stuntgres import errors as e
from stuntgres._copy_base import FLUSH_SIZE, BaseCopy
from stuntgres.copy import Copy
from tests.dbapi_util import ConnTestCase, status

ROWS = [(1, "one"), (2, "two"), (3, None)]


class CopyTest(ConnTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.conn = self.connect()
        self.cur = self.conn.cursor()
        self.cur.execute("create table t (a int4, b text)")
        self.conn.commit()

    def all_rows(self) -> list[Any]:
        return self.conn.execute("select a, b from t order by a").fetchall()

    def fill(self) -> None:
        self.cur.executemany("insert into t values (%s, %s)", ROWS)
        self.conn.commit()

    def test_names(self) -> None:
        self.assertIs(stuntgres.Copy, Copy)
        self.assertEqual(Copy.__module__, "stuntgres")
        self.assertTrue(issubclass(Copy, BaseCopy))
        self.assertEqual(FLUSH_SIZE, 32768)

    def test_write_blocks(self) -> None:
        cur = self.cur
        with cur.copy("copy t from stdin") as copy:
            self.assertIs(type(copy), Copy)
            self.assertIs(copy.cursor, cur)
            self.assertIs(copy.connection, self.conn)
            self.assertEqual(
                stuntgres.pq.TransactionStatus(self.conn.pgconn.transaction_status).name,
                "ACTIVE",
            )
            self.assertTrue(self.conn.lock.locked())
            self.assertIsNone(cur.pgresult)
            self.assertIsNone(copy.write(b"1\tone\n2\ttw"))
            copy.write("o\n")
            copy.write(bytearray(b"3\t"))
            copy.write(memoryview(b"\\N\n"))
        self.assertFalse(self.conn.lock.locked())
        self.assertEqual(status(self.conn), "INTRANS")
        self.assertEqual(cur.rowcount, 3)
        self.assertEqual(cur.statusmessage, "COPY 3")
        self.assertIsNone(cur.description)
        self.assertEqual(self.all_rows(), ROWS)

        # A retained COPY IN must reject locally even after native teardown.
        self.conn.close()
        with self.assertRaises(e.ProgrammingError) as raised:
            copy.read()
        self.assertEqual(
            str(raised.exception),
            "read() can be used only during COPY ... TO STDOUT",
        )
        with self.assertRaises(e.ProgrammingError) as raised:
            copy.read_row()
        self.assertEqual(
            str(raised.exception),
            "read_row() can be used only during COPY ... TO STDOUT",
        )
        with self.assertRaises(e.ProgrammingError) as raised:
            list(copy)
        self.assertEqual(
            str(raised.exception),
            "read() can be used only during COPY ... TO STDOUT",
        )
        with self.assertRaises(e.ProgrammingError) as raised:
            list(copy.rows())
        self.assertEqual(
            str(raised.exception),
            "read_row() can be used only during COPY ... TO STDOUT",
        )
        with self.assertRaises(e.ProgrammingError) as raised:
            copy.set_types([23, 25])
        self.assertEqual(
            str(raised.exception),
            "set_types() can be used only during COPY ... TO STDOUT",
        )

    def test_write_row(self) -> None:
        cur = self.cur
        cur.execute(
            "create table w (i int8, n numeric, s text, b bytea, d date,"
            " f bool, a int4[], j jsonb)"
        )
        rows = [
            (1, decimal.Decimal("1.50"), "tab\there\nnl\\back", b"\x00\xff\\",
             datetime.date(2024, 2, 29), True, [1, None, 3], None),
            (None, None, "", b"", None, False, [], None),
            (-5, decimal.Decimal("0"), "\\N", None, None, None, None, None),
        ]
        with cur.copy("copy w from stdin") as copy:
            for row in rows:
                self.assertIsNone(copy.write_row(row))
            copy.write_row([4, None, "caf\u00e9 \u20ac", None, None, None, None, None])
        self.assertEqual(cur.rowcount, 4)
        cur.execute("select i, n, s, b, d, f, a, j from w order by i nulls first")
        self.assertEqual(
            cur.fetchall(),
            [
                rows[1], rows[2], rows[0],
                (4, None, "caf\u00e9 \u20ac", None, None, None, None, None),
            ],
        )

    def test_many_rows_are_sent_in_blocks(self) -> None:
        cur = self.cur
        sent: list[int] = []
        real = _copygen.copy_write

        def counting(pgconn: Any, data: bytes) -> Any:
            sent.append(len(data))
            return real(pgconn, data)

        with mock.patch.object(_copygen, "copy_write", counting):
            with cur.copy("copy t from stdin") as copy:
                for number in range(10000):
                    copy.write_row((number, "x" * 20))
                self.assertEqual(len(sent), 7)
                self.assertTrue(all(FLUSH_SIZE <= n < FLUSH_SIZE + 30 for n in sent))
        self.assertEqual(len(sent), 8)
        self.assertEqual(sum(sent), 258890)
        self.assertEqual(cur.rowcount, 10000)
        self.assertEqual(
            self.conn.execute("select count(*), sum(a) from t").fetchone(),
            (10000, 49995000),
        )

    def test_read_blocks(self) -> None:
        self.fill()
        cur = self.cur
        with cur.copy("copy t to stdout") as copy:
            self.assertEqual(
                stuntgres.pq.TransactionStatus(self.conn.pgconn.transaction_status).name,
                "ACTIVE",
            )
            self.assertEqual(copy.read(), b"1\tone\n")
            self.assertEqual(list(copy), [b"2\ttwo\n", b"3\t\\N\n"])
            self.assertEqual(copy.read(), b"")
            self.assertEqual(copy.read(), b"")
            self.assertEqual(cur.rowcount, 3)
        self.assertEqual(cur.rowcount, 3)
        self.assertEqual(cur.statusmessage, "COPY 3")
        self.assertEqual(status(self.conn), "INTRANS")

        # EOF belongs to the completed copy, not to the live native connection.
        self.conn.close()
        self.assertEqual(copy.read(), b"")
        self.assertEqual(list(copy), [])

    def test_read_rows(self) -> None:
        self.fill()
        cur = self.cur
        with cur.copy("copy t to stdout") as copy:
            self.assertEqual(copy.read_row(), ("1", "one"))
            self.assertEqual(list(copy.rows()), [("2", "two"), ("3", None)])
            self.assertIsNone(copy.read_row())
        with cur.copy("copy t to stdout") as copy:
            self.assertIsNone(copy.set_types([23, 25]))
            copy_tx = copy._tx
            self.assertIsNotNone(copy_tx)
            copy_settings = copy_tx._result_settings
            self.assertEqual(list(copy.rows()), ROWS)

        self.assertFalse(self.conn.closed)
        cur.execute("set client_encoding to latin1")
        self.assertIsNone(cur.description)
        self.assertIsNotNone(cur._tx)
        self.assertIsNone(cur._tx._result_settings)
        cur.execute("select 'caf\u00e9'::text")
        later_tx = cur._tx
        self.assertIsNotNone(later_tx)
        self.assertIsNot(later_tx, copy_tx)
        later_settings = later_tx._result_settings
        self.assertIsNotNone(later_settings)
        self.assertIsNot(later_settings, copy_settings)
        self.assertEqual(later_settings.encoding, "iso8859-1")

        self.assertFalse(self.conn.lock.locked())
        self.assertIsNone(copy.set_types([23, 25]))
        self.assertEqual(
            copy_tx.load_sequence((b"1", b"caf\xc3\xa9")), (1, "caf\u00e9")
        )
        self.assertIsNotNone(copy_settings)
        self.assertEqual(copy_settings.encoding, "utf-8")
        self.assertIs(copy_tx._result_settings, copy_settings)
        self.assertIs(cur._tx, later_tx)
        self.assertIs(later_tx._result_settings, later_settings)
        self.assertEqual(cur.fetchone(), ("caf\u00e9",))
        self.assertIsNone(copy.read_row())
        self.assertEqual(list(copy.rows()), [])

        self.conn.close()
        self.assertIsNone(copy.set_types([23, 25]))
        self.assertIsNone(copy.read_row())
        self.assertEqual(list(copy.rows()), [])

    def test_leaving_early_reads_the_rest(self) -> None:
        cur = self.cur
        with cur.copy("copy (select generate_series(1, 20000)) to stdout") as copy:
            self.assertEqual(copy.read(), b"1\n")
        self.assertEqual(cur.rowcount, 20000)
        self.assertEqual(status(self.conn), "INTRANS")
        self.assertEqual(self.conn.execute("select 1").fetchone(), (1,))

    def test_repr(self) -> None:
        copy = self.cur.copy("copy t to stdout")
        self.assertRegex(repr(copy), r"^<stuntgres\.Copy \[new\] at 0x[0-9a-f]+>$")
        completed = threading.Event()
        outcome: list[BaseException | None] = []

        def reenter() -> None:
            try:
                with copy:
                    pass
            except BaseException as error:
                outcome.append(error)
            else:
                outcome.append(None)
            finally:
                completed.set()

        helper = threading.Thread(target=reenter)
        timely = False
        copy.__enter__()
        try:
            self.assertRegex(repr(copy), r"^<stuntgres\.Copy \[out\] at 0x[0-9a-f]+>$")
            helper.start()
            timely = completed.wait(5.0)
        finally:
            try:
                # Release the original block before joining a broken nested entry.
                copy.__exit__(None, None, None)
            finally:
                if helper.ident is not None:
                    helper.join(5.0)
        self.assertRegex(repr(copy), r"^<stuntgres\.Copy \[done\] at 0x[0-9a-f]+>$")
        self.assertFalse(helper.is_alive(), "nested COPY entry did not terminate")
        self.assertTrue(timely, "nested COPY entry waited for the original block")
        self.assertEqual(len(outcome), 1)
        self.assertIsInstance(outcome[0], e.ProgrammingError)
        self.assertEqual(str(outcome[0]), "a copy block cannot be entered twice")

        # NEW rejection must not consult a now-closed native connection either.
        unentered = self.cur.copy("copy t to stdout")
        self.conn.close()
        with self.assertRaises(e.ProgrammingError) as raised:
            unentered.read()
        self.assertEqual(
            str(raised.exception), "read() needs a copy block: use 'with'"
        )
        with self.assertRaises(e.ProgrammingError) as raised:
            unentered.read_row()
        self.assertEqual(
            str(raised.exception), "read_row() needs a copy block: use 'with'"
        )
        with self.assertRaises(e.ProgrammingError) as raised:
            list(unentered)
        self.assertEqual(
            str(raised.exception), "read() needs a copy block: use 'with'"
        )
        with self.assertRaises(e.ProgrammingError) as raised:
            list(unentered.rows())
        self.assertEqual(
            str(raised.exception), "read_row() needs a copy block: use 'with'"
        )
        with self.assertRaises(e.ProgrammingError) as raised:
            unentered.set_types([23, 25])
        self.assertEqual(
            str(raised.exception), "set_types() needs a copy block: use 'with'"
        )
