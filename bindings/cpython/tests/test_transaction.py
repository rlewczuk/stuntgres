"""Tests of Connection.transaction() blocks."""
from __future__ import annotations

from typing import Any

from stuntgres import errors as e
from stuntgres._conn_core import IsolationLevel
from stuntgres.transaction import BaseTransaction, Rollback, Transaction
from stuntgres.transaction import quote_identifier
from tests.dbapi_util import ConnTestCase, run, status

COUNT = "select count(*) from t"


class TransactionTest(ConnTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.conn = self.connect(autocommit=True)
        run(self.conn, "create table t (id int primary key)")
        self.seen = self.raw_notices(self.conn)

    def count(self, conn: Any = None) -> int:
        rows = run(self.conn if conn is None else conn, COUNT)
        return int(rows[0][0] or b"0")

    def test_commit(self) -> None:
        conn = self.conn
        tx = conn.transaction()
        self.assertIs(type(tx), Transaction)
        self.assertIsInstance(tx, BaseTransaction)
        self.assertEqual(Transaction.__module__, "stuntgres")
        self.assertIs(tx.connection, conn)
        self.assertIsNone(tx.savepoint_name)
        self.assertIs(tx.force_rollback, False)
        self.assertRegex(
            repr(tx),
            r"^<stuntgres\.Transaction \(inactive, savepoint None\) at 0x[0-9a-f]+>$",
        )
        with tx as entered:
            self.assertIs(entered, tx)
            self.assertEqual(status(conn), "INTRANS")
            self.assertRegex(repr(tx), r"\(active, savepoint None\)")
            run(conn, "insert into t values (1)")
            self.assertEqual(self.count(self.connect(autocommit=True)), 0)
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(self.count(self.connect(autocommit=True)), 1)
        self.assertEqual(self.seen, [])

    def test_rollback_on_exception(self) -> None:
        conn = self.conn
        with self.assertRaises(ValueError):
            with conn.transaction():
                run(conn, "insert into t values (1)")
                raise ValueError("stop")
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(self.count(), 0)

    def test_database_error_inside(self) -> None:
        conn = self.conn
        with self.assertRaises(e.IntegrityError) as caught:
            with conn.transaction():
                run(conn, "insert into t values (1)")
                run(conn, "insert into t values (1)")
        self.assertEqual(type(caught.exception).__name__, "UniqueViolation")
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(self.count(), 0)

    def test_nested(self) -> None:
        conn = self.conn
        with conn.transaction() as outer:
            run(conn, "insert into t values (1)")
            with conn.transaction() as inner:
                self.assertEqual(inner.savepoint_name, "_sg_tx_2")
                run(conn, "insert into t values (2)")
                with conn.transaction() as third:
                    self.assertEqual(third.savepoint_name, "_sg_tx_3")
            with self.assertRaises(ValueError):
                with conn.transaction() as failing:
                    self.assertEqual(failing.savepoint_name, "_sg_tx_2")
                    run(conn, "insert into t values (3)")
                    raise ValueError("stop")
            self.assertEqual(status(conn), "INTRANS")
            self.assertEqual(self.count(), 2)
            self.assertIsNone(outer.savepoint_name)
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(self.count(), 2)
        self.assertEqual(conn._num_transactions, 0)
        self.assertEqual(self.seen, [])

    def test_nested_error_is_recovered(self) -> None:
        conn = self.conn
        with conn.transaction():
            run(conn, "insert into t values (1)")
            with self.assertRaises(e.DataError):
                with conn.transaction():
                    run(conn, "insert into t values (2)")
                    run(conn, "select 1/0")
            self.assertEqual(status(conn), "INTRANS")
            run(conn, "insert into t values (3)")
        self.assertEqual(run(conn, "select id from t order by id"), [(b"1",), (b"3",)])

    def test_inside_an_implicit_transaction(self) -> None:
        conn = self.connect()
        run(conn, "insert into t values (1)")
        with conn.transaction() as tx:
            self.assertEqual(tx.savepoint_name, "_sg_tx_1")
            run(conn, "insert into t values (2)")
        self.assertEqual(status(conn), "INTRANS")
        self.assertEqual(self.count(), 0)
        conn.commit()
        self.assertEqual(self.count(), 2)

    def test_without_autocommit_the_outermost_block_commits(self) -> None:
        conn = self.connect()
        with conn.transaction():
            run(conn, "insert into t values (1)")
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(self.count(), 1)

    def test_savepoint_name(self) -> None:
        conn = self.conn
        with conn.transaction('my "sp"') as tx:
            self.assertEqual(tx.savepoint_name, 'my "sp"')
            run(conn, "insert into t values (1)")
            run(conn, 'rollback to "my ""sp"""')
            with conn.transaction("inner one") as inner:
                self.assertEqual(inner.savepoint_name, "inner one")
                run(conn, "insert into t values (2)")
                run(conn, 'rollback to "inner one"')
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(self.count(), 0)

    def test_force_rollback(self) -> None:
        conn = self.conn
        with conn.transaction(force_rollback=True) as tx:
            self.assertIs(tx.force_rollback, True)
            run(conn, "insert into t values (1)")
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(self.count(), 0)
        with conn.transaction():
            run(conn, "insert into t values (1)")
            with conn.transaction(force_rollback=True):
                run(conn, "insert into t values (2)")
        self.assertEqual(run(conn, "select id from t"), [(b"1",)])

    def test_rollback_exception(self) -> None:
        conn = self.conn
        with conn.transaction():
            run(conn, "insert into t values (1)")
            raise Rollback()
        self.assertEqual(self.count(), 0)
        with conn.transaction():
            run(conn, "insert into t values (1)")
            with conn.transaction():
                run(conn, "insert into t values (2)")
                raise Rollback
            run(conn, "insert into t values (3)")
        self.assertEqual(run(conn, "select id from t order by id"), [(b"1",), (b"3",)])
        with conn.transaction() as outer:
            run(conn, "insert into t values (4)")
            with conn.transaction():
                raise Rollback(outer)
            self.fail("the outer block was left")  # pragma: no cover
        self.assertEqual(self.count(), 2)
        with self.assertRaises(Rollback):
            with conn.transaction():
                raise Rollback(BaseTransaction(conn))
        self.assertEqual(Rollback.__module__, "stuntgres")
        self.assertIs(Rollback(outer).transaction, outer)
        self.assertIsNone(Rollback().transaction)

    def test_options_apply_to_the_block(self) -> None:
        conn = self.conn
        conn.isolation_level = IsolationLevel.SERIALIZABLE
        conn.read_only = True
        with conn.transaction():
            shown = run(
                conn,
                "select current_setting('transaction_isolation'),"
                " current_setting('transaction_read_only')",
            )
        self.assertEqual(shown, [(b"serializable", b"on")])

    def test_commit_and_attribute_changes_are_refused_inside(self) -> None:
        conn = self.conn
        with conn.transaction():
            for name in ("commit", "rollback"):
                with self.assertRaises(e.ProgrammingError) as caught:
                    getattr(conn, name)()
                self.assertEqual(
                    str(caught.exception),
                    f"{name}() cannot be used inside a transaction() block",
                )
            with self.assertRaises(e.ProgrammingError):
                conn.autocommit = False
            self.assertEqual(status(conn), "INTRANS")
        conn.commit()

    def test_failing_commit_of_the_block(self) -> None:
        conn = self.conn
        run(conn, "create table p (id int primary key)")
        run(
            conn,
            "create table ch (pid int references p (id) deferrable initially deferred)",
        )
        with self.assertRaises(e.IntegrityError) as caught:
            with conn.transaction():
                run(conn, "insert into ch values (42)")
        self.assertEqual(type(caught.exception).__name__, "ForeignKeyViolation")
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(conn._num_transactions, 0)

    def test_error_caught_inside_a_nested_block(self) -> None:
        conn = self.conn
        with self.assertRaises(e.InternalError) as caught:
            with conn.transaction():
                with conn.transaction():
                    try:
                        run(conn, "select 1/0")
                    except e.DataError:
                        pass
        self.assertEqual(type(caught.exception).__name__, "InFailedSqlTransaction")
        self.assertEqual(status(conn), "IDLE")

    def test_misuse(self) -> None:
        conn = self.conn
        tx = conn.transaction()
        with tx:
            with self.assertRaises(e.ProgrammingError) as caught:
                tx.__enter__()
            self.assertEqual(
                str(caught.exception), "a transaction block cannot be entered twice"
            )
        with self.assertRaises(e.ProgrammingError) as caught:
            tx.__exit__(None, None, None)
        self.assertEqual(
            str(caught.exception),
            "transaction blocks must be left in the reverse order of entering",
        )
        outer, inner = conn.transaction(), conn.transaction()
        outer.__enter__()
        inner.__enter__()
        with self.assertRaises(e.ProgrammingError):
            outer.__exit__(None, None, None)
        inner.__exit__(None, None, None)
        outer.__exit__(None, None, None)
        self.assertEqual(status(conn), "IDLE")
        conn._tpc = object()
        with self.assertRaises(e.ProgrammingError) as caught:
            conn.transaction().__enter__()
        self.assertEqual(
            str(caught.exception),
            "transaction() cannot be used during a two-phase transaction",
        )
        conn._tpc = None
        self.assertIs(conn.lock.locked(), False)

    def test_closed_connection(self) -> None:
        conn = self.connect(autocommit=True)
        with self.assertRaises(ValueError):
            with conn.transaction():
                conn.close()
                raise ValueError("stop")
        with self.assertRaises(e.OperationalError) as caught:
            with conn.transaction():
                self.fail("entered")  # pragma: no cover
        self.assertEqual(str(caught.exception), "the connection is closed")
        conn = self.connect(autocommit=True)
        with self.assertRaises(e.OperationalError):
            with conn.transaction():
                conn.close()
        self.assertEqual(conn._num_transactions, 0)

    def test_quote_identifier(self) -> None:
        self.assertEqual(quote_identifier("abc"), '"abc"')
        self.assertEqual(quote_identifier('a "b" c'), '"a ""b"" c"')
        self.assertEqual(quote_identifier(""), '""')
        with self.assertRaises(e.ProgrammingError) as caught:
            quote_identifier("a\x00b")
        self.assertEqual(
            str(caught.exception), "an identifier cannot contain NUL characters"
        )
