"""Tests of the Copy object: errors, aborts, formats and other edges."""
from __future__ import annotations

import datetime
import decimal
import threading
from typing import Any
from unittest import mock

from stuntgres import _copygen
from stuntgres import errors as e
from tests.dbapi_util import ConnTestCase, status

ROWS = [(1, "one"), (2, "two"), (3, None)]
MANY = "copy (select generate_series(1, 5000000)) to stdout"


class CopyEdgesTest(ConnTestCase):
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

    def test_exception_aborts_copy_in(self) -> None:
        cur = self.cur
        with self.assertRaises(ValueError) as caught:
            with cur.copy("copy t from stdin") as copy:
                copy.write_row((1, "one"))
                raise ValueError("boom")
        self.assertEqual(str(caught.exception), "boom")
        self.assertFalse(self.conn.lock.locked())
        self.assertEqual(status(self.conn), "INERROR")
        self.assertEqual(cur.rowcount, -1)
        self.assertIsNone(cur.pgresult)
        self.conn.rollback()
        self.assertEqual(self.all_rows(), [])

    def test_the_abort_message(self) -> None:
        self.conn.rollback()
        self.conn.autocommit = True
        seen: list[Any] = []
        real = _copygen.copy_end

        def spying(pgconn: Any, error: Any = None) -> Any:
            seen.append(error)
            return real(pgconn, error)

        with mock.patch.object(_copygen, "copy_end", spying):
            with self.assertRaises(KeyError):
                with self.cur.copy("copy t from stdin"):
                    raise KeyError("k\x00ey")
        self.assertEqual(seen, [b"aborted by the client: KeyError: 'k\\x00ey'"])
        self.assertEqual(status(self.conn), "IDLE")

    def test_exception_cancels_copy_out(self) -> None:
        cur = self.cur
        with self.assertRaises(ValueError):
            with cur.copy(MANY) as copy:
                self.assertEqual(copy.read(), b"1\n")
                raise ValueError("boom")
        self.assertEqual(status(self.conn), "INERROR")
        self.assertIsNone(cur.pgresult)
        self.conn.rollback()
        self.assertEqual(self.conn.execute("select 1").fetchone(), (1,))

    def test_exception_after_the_end_of_copy_out(self) -> None:
        self.fill()
        cur = self.cur
        with self.assertRaises(ValueError):
            with cur.copy("copy t to stdout") as copy:
                self.assertEqual(len(list(copy)), 3)
                raise ValueError("boom")
        self.assertEqual(status(self.conn), "INTRANS")
        self.assertEqual(cur.rowcount, 3)

    def test_server_error_at_the_end_of_copy_in(self) -> None:
        cur = self.cur
        with self.assertRaises(e.DataError) as caught:
            with cur.copy("copy t from stdin") as copy:
                copy.write(b"1\tone\nx\tbad\n")
        self.assertEqual(caught.exception.sqlstate, "22P02")
        self.assertEqual(
            str(caught.exception).splitlines()[0],
            'invalid input syntax for type integer: "x"',
        )
        self.assertEqual(caught.exception.diag.context, 'COPY t, line 2, column a: "x"')
        self.assertFalse(self.conn.lock.locked())
        self.assertEqual(status(self.conn), "INERROR")
        self.assertIsNone(cur.pgresult)

    def test_server_error_during_copy_out(self) -> None:
        cur = self.cur
        got: list[bytes] = []
        with self.assertRaises(e.DataError) as caught:
            with cur.copy(
                "copy (select 10/(3-g) from generate_series(1,5) g) to stdout"
            ) as copy:
                for block in copy:
                    got.append(block)
        self.assertEqual(got, [b"5\n", b"10\n"])
        self.assertEqual(caught.exception.sqlstate, "22012")
        self.assertEqual(status(self.conn), "INERROR")

    def test_cancel_during_copy_out(self) -> None:
        cur = self.cur
        with self.assertRaises(e.OperationalError) as caught:
            with cur.copy(MANY) as copy:
                self.assertEqual(copy.read(), b"1\n")
                self.conn.cancel()
                for _block in copy:
                    pass
        self.assertEqual(caught.exception.sqlstate, "57014")
        self.assertEqual(type(caught.exception).__name__, "QueryCanceled")

    def test_statements_that_start_no_copy(self) -> None:
        cur = self.cur
        with self.assertRaises(e.ProgrammingError) as caught:
            with cur.copy("select 1"):
                self.fail("the block must not run")
        self.assertEqual(
            str(caught.exception),
            "copy() needs a COPY ... FROM STDIN or COPY ... TO STDOUT statement",
        )
        self.assertFalse(self.conn.lock.locked())
        self.assertEqual(status(self.conn), "INTRANS")
        with self.assertRaises(e.ProgrammingError) as caught:
            with cur.copy("copy nosuch from stdin"):
                self.fail("the block must not run")
        self.assertEqual(caught.exception.sqlstate, "42P01")
        self.assertFalse(self.conn.lock.locked())
        self.conn.rollback()
        with self.assertRaises(e.ProgrammingError) as caught:
            with cur.copy("copy t to stdout; select 1"):
                self.fail("the block must not run")
        self.assertEqual(caught.exception.sqlstate, "42601")
        self.assertEqual(
            str(caught.exception).splitlines()[0],
            "cannot insert multiple commands into a prepared statement",
        )

    def test_parameters(self) -> None:
        self.conn.rollback()
        self.conn.autocommit = True
        cur = self.cur
        for params in ((42,), {"n": 42}):
            ph = "%s" if isinstance(params, tuple) else "%(n)s"
            with self.assertRaises(e.NotSupportedError) as caught:
                with cur.copy(f"copy (select {ph}::int4) to stdout", params):
                    self.fail("the block must not run")
            self.assertEqual(
                str(caught.exception),
                "copy() cannot bind parameters: PostgreSQL accepts none in a COPY"
                " statement",
            )
            self.assertFalse(self.conn.lock.locked())
        self.assertEqual(status(self.conn), "IDLE")
        with cur.copy("copy (select 'a%%b') to stdout", ()) as copy:
            self.assertEqual(copy.read(), b"a%b\n")
        with cur.copy("copy (select 'a%%b') to stdout", {}) as copy:
            self.assertEqual(copy.read(), b"a%b\n")
        with cur.copy("copy (select 'a%%b') to stdout") as copy:
            self.assertEqual(copy.read(), b"a%%b\n")

    def test_other_formats(self) -> None:
        cur = self.cur
        with cur.copy("copy t from stdin (format csv)") as copy:
            copy.write('8,"eight, with comma"\n')
        with cur.copy("copy t to stdout (format csv, header)") as copy:
            self.assertEqual(list(copy), [b"a,b\n", b'8,"eight, with comma"\n'])
        with cur.copy("copy t to stdout (format binary)") as copy:
            data = b"".join(copy)
            with self.assertRaises(e.NotSupportedError) as caught:
                copy.read_row()
            self.assertEqual(
                str(caught.exception), "read_row() supports only the text format"
            )
        self.assertEqual(data[:11], b"PGCOPY\n\xff\r\n\x00")
        self.assertEqual(len(data), 52)
        with cur.copy("copy t from stdin (format binary)") as copy:
            with self.assertRaises(e.NotSupportedError) as caught:
                copy.write_row((1, "x"))
            self.assertEqual(
                str(caught.exception), "write_row() supports only the text format"
            )
            copy.write(data)
        self.assertEqual(cur.rowcount, 1)
        self.assertEqual(self.all_rows(), [(8, "eight, with comma")] * 2)

    def test_execute_still_refuses_copy(self) -> None:
        with self.assertRaises(e.ProgrammingError) as caught:
            self.cur.execute("copy t to stdout")
        self.assertEqual(
            str(caught.exception), "COPY cannot be run with execute() or executemany()"
        )

    def test_another_thread_waits_for_the_block(self) -> None:
        self.fill()
        cur = self.cur
        other = self.conn.cursor()
        done: list[Any] = []
        errors: list[BaseException] = []
        acquiring = threading.Event()
        completed = threading.Event()
        real_lock = self.conn.lock

        class LockObserver:
            """Observe the worker without changing the real lock's semantics."""

            def acquire(self, *args: Any, **kwargs: Any) -> bool:
                if threading.current_thread() is thread:
                    acquiring.set()
                return real_lock.acquire(*args, **kwargs)

            def release(self) -> None:
                real_lock.release()

            def locked(self) -> bool:
                return real_lock.locked()

            def __enter__(self) -> LockObserver:
                self.acquire()
                return self

            def __exit__(self, *exc: Any) -> None:
                self.release()

        def work() -> None:
            try:
                done.append(other.execute("select 7").fetchone())
            except BaseException as error:
                errors.append(error)
            finally:
                completed.set()

        thread = threading.Thread(target=work)
        primary: BaseException | None = None
        self.conn.lock = LockObserver()
        try:
            with cur.copy("copy t to stdout") as copy:
                thread.start()
                self.assertEqual(copy.read(), b"1\tone\n")
                self.assertTrue(acquiring.wait(10), "competing cursor did not acquire")
                self.assertEqual(done, [])
        except BaseException as error:
            primary = error
            raise
        finally:
            try:
                # COPY must release its lock before the competing cursor is joined.
                if thread.ident is not None:
                    thread.join(10)
                    self.assertFalse(
                        thread.is_alive(), "competing cursor did not terminate"
                    )
                self.conn.lock = real_lock
                if thread.ident is not None:
                    self.assertTrue(completed.is_set())
                if errors:
                    raise errors[0]
            except BaseException as cleanup_error:
                if primary is not None:
                    raise primary from cleanup_error
                raise
        self.assertEqual(done, [(7,)])

    def test_set_types(self) -> None:
        cur = self.cur
        query = (
            "copy (select 1.50::numeric, date '2024-02-29', '{1,NULL,3}'::int4[],"
            " '\\x00ff5c'::bytea, E'tab\\there\\\\N', NULL::int4, true) to stdout"
        )
        with cur.copy(query) as copy:
            self.assertEqual(
                copy.read_row(),
                ("1.50", "2024-02-29", "{1,NULL,3}", "\\x00ff5c", "tab\there\\N",
                 None, "t"),
            )
        with cur.copy(query) as copy:
            copy.set_types([1700, 1082, 1007, 17, 25, 23, 16])
            self.assertEqual(
                copy.read_row(),
                (decimal.Decimal("1.50"), datetime.date(2024, 2, 29), [1, None, 3],
                 b"\x00\xff\\", "tab\there\\N", None, True),
            )
        with cur.copy(query) as copy:
            with self.assertRaises(e.ProgrammingError) as caught:
                copy.set_types([23])
            self.assertEqual(
                str(caught.exception), "set_types() got 1 types for 7 columns"
            )

    def test_wrong_use(self) -> None:
        self.fill()
        cur = self.cur
        copy = cur.copy("copy t to stdout")
        with self.assertRaises(e.ProgrammingError) as caught:
            copy.read()
        self.assertEqual(str(caught.exception), "read() needs a copy block: use 'with'")
        with copy:
            with self.assertRaises(e.ProgrammingError) as caught:
                copy.write(b"x")
            self.assertEqual(
                str(caught.exception),
                "write() can be used only during COPY ... FROM STDIN",
            )
            with self.assertRaises(e.ProgrammingError) as caught:
                copy.write_row((1,))
            self.assertEqual(
                str(caught.exception),
                "write_row() can be used only during COPY ... FROM STDIN",
            )
        with self.assertRaises(e.ProgrammingError) as caught:
            with copy:
                self.fail("the block must not run")
        self.assertEqual(str(caught.exception), "a copy block cannot be entered twice")
        self.assertFalse(self.conn.lock.locked())
        with cur.copy("copy t from stdin") as copy:
            for method in (copy.read, copy.read_row):
                with self.assertRaises(e.ProgrammingError) as caught:
                    method()
                self.assertEqual(
                    str(caught.exception),
                    f"{method.__name__}() can be used only during COPY ... TO STDOUT",
                )
            with self.assertRaises(TypeError) as caught_type:
                copy.write(5)  # type: ignore[arg-type]
            self.assertEqual(
                str(caught_type.exception), "cannot write int: use bytes or str"
            )
        cur.close()
        with self.assertRaises(e.InterfaceError) as caught_closed:
            with cur.copy("copy t to stdout"):
                self.fail("the block must not run")
        self.assertEqual(str(caught_closed.exception), "the cursor is closed")
        self.assertFalse(self.conn.lock.locked())
