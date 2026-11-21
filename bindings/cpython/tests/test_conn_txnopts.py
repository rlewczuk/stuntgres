"""Tests of isolation_level, read_only and deferrable."""
from __future__ import annotations

from stuntgres import errors as e
from stuntgres._conn_core import IsolationLevel
from tests.dbapi_util import ConnTestCase, run, status

SHOW = (
    "select current_setting('transaction_isolation'),"
    " current_setting('transaction_read_only'),"
    " current_setting('transaction_deferrable')"
)


class TxnOptionsTest(ConnTestCase):
    def test_defaults(self) -> None:
        conn = self.connect()
        self.assertIsNone(conn.isolation_level)
        self.assertIsNone(conn.read_only)
        self.assertIsNone(conn.deferrable)
        self.assertEqual(conn._begin_statement(), b"BEGIN")
        self.assertEqual(run(conn, SHOW), [(b"read committed", b"off", b"off")])

    def test_begin_statements(self) -> None:
        conn = self.connect()
        cases = [
            (IsolationLevel.READ_UNCOMMITTED, None, None,
             b"BEGIN ISOLATION LEVEL READ UNCOMMITTED",
             (b"read uncommitted", b"off", b"off")),
            (IsolationLevel.READ_COMMITTED, None, None,
             b"BEGIN ISOLATION LEVEL READ COMMITTED",
             (b"read committed", b"off", b"off")),
            (IsolationLevel.REPEATABLE_READ, None, None,
             b"BEGIN ISOLATION LEVEL REPEATABLE READ",
             (b"repeatable read", b"off", b"off")),
            (IsolationLevel.SERIALIZABLE, None, None,
             b"BEGIN ISOLATION LEVEL SERIALIZABLE",
             (b"serializable", b"off", b"off")),
            (None, True, None, b"BEGIN READ ONLY",
             (b"read committed", b"on", b"off")),
            (None, False, None, b"BEGIN READ WRITE",
             (b"read committed", b"off", b"off")),
            (None, None, True, b"BEGIN DEFERRABLE",
             (b"read committed", b"off", b"on")),
            (None, None, False, b"BEGIN NOT DEFERRABLE",
             (b"read committed", b"off", b"off")),
            (IsolationLevel.SERIALIZABLE, True, True,
             b"BEGIN ISOLATION LEVEL SERIALIZABLE READ ONLY DEFERRABLE",
             (b"serializable", b"on", b"on")),
            (IsolationLevel.REPEATABLE_READ, False, False,
             b"BEGIN ISOLATION LEVEL REPEATABLE READ READ WRITE NOT DEFERRABLE",
             (b"repeatable read", b"off", b"off")),
        ]
        for level, read_only, deferrable, statement, shown in cases:
            conn.isolation_level = level
            conn.read_only = read_only
            conn.deferrable = deferrable
            self.assertEqual(conn._begin_statement(), statement)
            self.assertEqual(run(conn, SHOW), [shown], statement)
            conn.rollback()

    def test_values(self) -> None:
        conn = self.connect()
        conn.isolation_level = 4  # type: ignore[assignment]
        self.assertIs(conn.isolation_level, IsolationLevel.SERIALIZABLE)
        conn.set_isolation_level(IsolationLevel.READ_COMMITTED)
        self.assertIs(conn.isolation_level, IsolationLevel.READ_COMMITTED)
        with self.assertRaises(ValueError):
            conn.isolation_level = 5  # type: ignore[assignment]
        self.assertIs(conn.isolation_level, IsolationLevel.READ_COMMITTED)
        conn.set_isolation_level(None)
        self.assertIsNone(conn.isolation_level)
        conn.read_only = 1  # type: ignore[assignment]
        self.assertIs(conn.read_only, True)
        conn.set_read_only(False)
        self.assertIs(conn.read_only, False)
        conn.set_read_only(None)
        self.assertIsNone(conn.read_only)
        conn.deferrable = 0  # type: ignore[assignment]
        self.assertIs(conn.deferrable, False)
        conn.set_deferrable(True)
        self.assertIs(conn.deferrable, True)
        conn.set_deferrable(None)
        self.assertIsNone(conn.deferrable)

    def test_no_change_inside_a_transaction(self) -> None:
        conn = self.connect()
        run(conn, "select 1")
        cases = {
            "isolation_level": IsolationLevel.SERIALIZABLE,
            "read_only": True,
            "deferrable": True,
        }
        for name, value in cases.items():
            with self.assertRaises(e.ProgrammingError) as caught:
                setattr(conn, name, value)
            self.assertEqual(
                str(caught.exception),
                f"cannot change {name} inside a transaction"
                " (transaction status INTRANS)",
            )
            with self.assertRaises(e.ProgrammingError):
                getattr(conn, "set_" + name)(value)
            self.assertIsNone(getattr(conn, name))
        self.assertIs(conn.lock.locked(), False)
        conn.rollback()
        conn.read_only = True
        self.assertIs(conn.read_only, True)

    def test_read_only_is_enforced(self) -> None:
        conn = self.connect()
        run(conn, "create table t (id int)")
        conn.commit()
        conn.read_only = True
        with self.assertRaises(e.InternalError) as caught:
            run(conn, "insert into t values (1)")
        self.assertEqual(type(caught.exception).__name__, "ReadOnlySqlTransaction")
        self.assertEqual(
            str(caught.exception), "cannot execute INSERT in a read-only transaction"
        )
        self.assertEqual(status(conn), "INERROR")
        conn.rollback()
        conn.read_only = False
        run(conn, "insert into t values (1)")
        conn.commit()

    def test_none_leaves_the_session_default(self) -> None:
        conn = self.connect(autocommit=True)
        run(conn, "set default_transaction_isolation = 'serializable'")
        run(conn, "set default_transaction_read_only = on")
        conn.autocommit = False
        self.assertEqual(run(conn, SHOW), [(b"serializable", b"on", b"off")])
        conn.rollback()
        conn.read_only = False
        self.assertEqual(run(conn, SHOW), [(b"serializable", b"off", b"off")])
        conn.rollback()

    def test_autocommit_ignores_the_options(self) -> None:
        conn = self.connect(autocommit=True)
        conn.isolation_level = IsolationLevel.SERIALIZABLE
        conn.read_only = True
        self.assertEqual(run(conn, SHOW), [(b"read committed", b"off", b"off")])

    def test_closed_connection(self) -> None:
        conn = self.connect()
        conn.close()
        with self.assertRaises(e.OperationalError) as caught:
            conn.read_only = True
        self.assertEqual(str(caught.exception), "the connection is closed")
        self.assertIsNone(conn.read_only)
