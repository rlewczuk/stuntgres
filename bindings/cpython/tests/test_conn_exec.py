"""Tests of the command path: implicit BEGIN, commit, rollback, autocommit."""
from __future__ import annotations

import threading
from typing import Any

from stuntgres import errors as e
from stuntgres.connection import Connection
from tests.dbapi_util import ConnTestCase, run, status


class ExecTest(ConnTestCase):
    def test_implicit_begin_and_commit(self) -> None:
        conn = self.connect()
        seen = self.raw_notices(conn)
        self.assertIs(conn.autocommit, False)
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(run(conn, "select 1"), [(b"1",)])
        self.assertEqual(status(conn), "INTRANS")
        self.assertEqual(run(conn, "select 2"), [(b"2",)])
        self.assertEqual(status(conn), "INTRANS")
        conn.commit()
        self.assertEqual(status(conn), "IDLE")
        # A second BEGIN would have raised warning 25001: one was sent.
        self.assertEqual(seen, [])

    def test_commit_and_rollback_send_nothing_when_idle(self) -> None:
        conn = self.connect()
        seen = self.raw_notices(conn)
        conn.commit()
        conn.rollback()
        # COMMIT or ROLLBACK outside a transaction raises warning 25P01.
        self.assertEqual(seen, [])
        self.assertEqual(status(conn), "IDLE")
        self.assertIs(conn.lock.locked(), False)

    def test_committed_data_is_seen_by_another_connection(self) -> None:
        writer = self.connect()
        reader = self.connect(autocommit=True)
        run(writer, "create table t (id int primary key, v text)")
        run(writer, "insert into t values (1, 'a')")
        count = "select count(*) from pg_class where relname = 't'"
        self.assertEqual(run(reader, count), [(b"0",)])
        writer.commit()
        self.assertEqual(run(reader, count), [(b"1",)])
        self.assertEqual(run(reader, "select id, v from t"), [(b"1", b"a")])
        run(writer, "insert into t values (2, 'b')")
        self.assertEqual(run(reader, "select count(*) from t"), [(b"1",)])
        self.assertEqual(run(writer, "select count(*) from t"), [(b"2",)])
        writer.rollback()
        self.assertEqual(status(writer), "IDLE")
        self.assertEqual(run(reader, "select count(*) from t"), [(b"1",)])

    def test_error_then_statement_then_rollback(self) -> None:
        conn = self.connect()
        run(conn, "select 1")
        with self.assertRaises(e.DataError) as caught:
            run(conn, "select 1/0")
        self.assertEqual(type(caught.exception).__name__, "DivisionByZero")
        self.assertEqual(str(caught.exception), "division by zero")
        self.assertEqual(caught.exception.sqlstate, "22012")
        self.assertEqual(status(conn), "INERROR")
        self.assertIs(conn.lock.locked(), False)
        with self.assertRaises(e.InternalError) as caught2:
            run(conn, "select 1")
        self.assertEqual(type(caught2.exception).__name__, "InFailedSqlTransaction")
        self.assertEqual(
            str(caught2.exception),
            "current transaction is aborted, commands ignored until end of"
            " transaction block",
        )
        self.assertEqual(status(conn), "INERROR")
        conn.rollback()
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(run(conn, "select 3"), [(b"3",)])

    def test_commit_after_an_error_rolls_back(self) -> None:
        conn = self.connect()
        run(conn, "create table t (id int)")
        with self.assertRaises(e.DataError):
            run(conn, "select 1/0")
        conn.commit()
        self.assertEqual(status(conn), "IDLE")
        count = "select count(*) from pg_class where relname = 't'"
        self.assertEqual(run(conn, count), [(b"0",)])

    def test_error_outside_a_transaction(self) -> None:
        conn = self.connect(autocommit=True)
        with self.assertRaises(e.ProgrammingError) as caught:
            run(conn, "select * from nosuch")
        self.assertEqual(type(caught.exception).__name__, "UndefinedTable")
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(run(conn, "select 1"), [(b"1",)])

    def test_autocommit(self) -> None:
        conn = self.connect(autocommit=True)
        self.assertIs(conn.autocommit, True)
        run(conn, "create table t (id int)")
        self.assertEqual(status(conn), "IDLE")
        other = self.connect(autocommit=True)
        self.assertEqual(run(other, "select count(*) from t"), [(b"0",)])
        conn.autocommit = False
        self.assertIs(conn.autocommit, False)
        run(conn, "insert into t values (1)")
        self.assertEqual(status(conn), "INTRANS")
        with self.assertRaises(e.ProgrammingError) as caught:
            conn.autocommit = True
        self.assertEqual(
            str(caught.exception),
            "cannot change autocommit inside a transaction"
            " (transaction status INTRANS)",
        )
        with self.assertRaises(e.ProgrammingError):
            conn.set_autocommit(True)
        self.assertIs(conn.autocommit, False)
        conn.rollback()
        conn.set_autocommit(1)  # type: ignore[arg-type]
        self.assertIs(conn.autocommit, True)
        self.assertIs(conn.lock.locked(), False)

    def test_transaction_control_sent_as_sql(self) -> None:
        conn = self.connect(autocommit=True)
        seen = self.raw_notices(conn)
        run(conn, "begin")
        self.assertEqual(status(conn), "INTRANS")
        run(conn, "create table t (id int)")
        conn.rollback()
        self.assertEqual(status(conn), "IDLE")
        count = "select count(*) from pg_class where relname = 't'"
        self.assertEqual(run(conn, count), [(b"0",)])
        conn.set_autocommit(False)
        run(conn, "create table t (id int)")
        run(conn, "commit")
        self.assertEqual(status(conn), "IDLE")
        conn.commit()
        self.assertEqual(run(conn, count), [(b"1",)])
        self.assertEqual(status(conn), "INTRANS")
        run(conn, "rollback")
        self.assertEqual(status(conn), "IDLE")
        conn.rollback()
        self.assertEqual(seen, [])

    def test_failing_commit(self) -> None:
        conn = self.connect()
        run(conn, "create table p (id int primary key)")
        run(
            conn,
            "create table ch (id int primary key,"
            " pid int references p (id) deferrable initially deferred)",
        )
        conn.commit()
        run(conn, "insert into ch values (1, 42)")
        with self.assertRaises(e.IntegrityError) as caught:
            conn.commit()
        self.assertEqual(type(caught.exception).__name__, "ForeignKeyViolation")
        self.assertEqual(
            str(caught.exception),
            'insert or update on table "ch" violates foreign key constraint'
            ' "ch_pid_fkey"\n'
            'DETAIL:  Key (pid)=(42) is not present in table "p".',
        )
        self.assertEqual(caught.exception.diag.constraint_name, "ch_pid_fkey")
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(run(conn, "select count(*) from ch"), [(b"0",)])

    def test_close_rolls_back(self) -> None:
        conn = self.connect()
        run(conn, "create table t (id int)")
        conn.commit()
        run(conn, "insert into t values (1)")
        conn.close()
        other = self.connect(autocommit=True)
        self.assertEqual(run(other, "select count(*) from t"), [(b"0",)])
        for method in (conn.commit, conn.rollback):
            with self.assertRaises(e.OperationalError) as caught:
                method()
            self.assertEqual(str(caught.exception), "the connection is closed")
        with self.assertRaises(e.OperationalError):
            conn.autocommit = True

    def test_with_commits_and_closes(self) -> None:
        with Connection.connect(self.conninfo) as conn:
            run(conn, "create table t (id int)")
            run(conn, "insert into t values (1)")
        self.assertIs(conn.closed, True)
        other = self.connect(autocommit=True)
        self.assertEqual(run(other, "select count(*) from t"), [(b"1",)])

    def test_with_rolls_back_on_error_and_closes(self) -> None:
        with self.assertRaises(ValueError):
            with Connection.connect(self.conninfo) as conn:
                run(conn, "create table t (id int)")
                raise ValueError("stop")
        self.assertIs(conn.closed, True)
        other = self.connect(autocommit=True)
        count = "select count(*) from pg_class where relname = 't'"
        self.assertEqual(run(other, count), [(b"0",)])

    def test_with_after_close_and_after_a_database_error(self) -> None:
        with Connection.connect(self.conninfo) as conn:
            conn.close()
        with self.assertRaises(e.DataError):
            with Connection.connect(self.conninfo) as conn:
                run(conn, "select 1/0")
        self.assertIs(conn.closed, True)

    def test_commit_is_refused_while_something_else_manages(self) -> None:
        conn = self.connect()
        conn._num_transactions = 1
        for name in ("commit", "rollback"):
            with self.assertRaises(e.ProgrammingError) as caught:
                getattr(conn, name)()
            self.assertEqual(
                str(caught.exception),
                f"{name}() cannot be used inside a transaction() block",
            )
        conn._num_transactions = 0
        conn._tpc = object()
        for name in ("commit", "rollback"):
            with self.assertRaises(e.ProgrammingError) as caught:
                getattr(conn, name)()
            self.assertEqual(
                str(caught.exception),
                f"{name}() cannot be used during a two-phase transaction",
            )
        conn._tpc = None
        conn.commit()

    def test_threads_share_a_connection(self) -> None:
        conn = self.connect(autocommit=True)
        results: dict[int, list[Any]] = {}
        errors: list[BaseException] = []

        def worker(number: int) -> None:
            try:
                results[number] = [
                    run(conn, f"select {number * 1000 + i}")[0][0] for i in range(25)
                ]
            except BaseException as exc:
                errors.append(exc)

        threads = [threading.Thread(target=worker, args=(n,)) for n in range(4)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join()
        self.assertEqual(errors, [])
        for number in range(4):
            expected = [str(number * 1000 + i).encode() for i in range(25)]
            self.assertEqual(results[number], expected)
