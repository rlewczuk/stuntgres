"""Tests of the module surface: the names of the package stuntgres."""
from __future__ import annotations

import os
import pickle
import subprocess
import sys
import unittest

import stuntgres
from stuntgres import errors as e
from tests import support

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
EXPECTED = [
    "AsyncConnection", "AsyncCursor", "AsyncTransaction", "BINARY", "Binary",
    "Column", "Connection", "ConnectionInfo", "Cursor", "DATETIME", "DataError",
    "DatabaseError", "Date", "DateFromTicks", "Error", "IntegrityError",
    "InterfaceError", "InternalError", "IsolationLevel", "NUMBER",
    "NotSupportedError", "Notify", "OperationalError", "ProgrammingError",
    "ROWID", "Rollback", "STRING", "Time", "TimeFromTicks", "Timestamp",
    "TimestampFromTicks", "Transaction", "Warning", "__version__", "adapters",
    "apilevel", "connect", "errors", "paramstyle", "pq", "rows", "threadsafety",
]
FEATURES = [
    "Copy", "AsyncCopy", "ServerCursor", "AsyncServerCursor", "Xid", "drop_cluster",
    "libspq_version",
]


def in_a_fresh_process(code: str) -> str:
    """Run code in a new interpreter with the package on its path."""
    env = dict(os.environ, PYTHONPATH=ROOT)
    done = subprocess.run(
        [sys.executable, "-W", "error", "-c", code],
        capture_output=True, text=True, timeout=60, env=env,
    )
    assert done.returncode == 0, done.stderr
    return done.stdout.strip()


class ModuleTest(unittest.TestCase):
    def test_globals(self) -> None:
        self.assertEqual(stuntgres.apilevel, "2.0")
        self.assertEqual(stuntgres.threadsafety, 2)
        self.assertEqual(stuntgres.paramstyle, "pyformat")
        self.assertEqual(stuntgres.__version__, "0.1.0")

    def test_all(self) -> None:
        self.assertEqual(stuntgres.__all__, EXPECTED + FEATURES)
        for name in EXPECTED + FEATURES:
            self.assertTrue(hasattr(stuntgres, name), name)
        with self.assertRaises(AttributeError) as caught:
            stuntgres.nosuch
        self.assertEqual(
            str(caught.exception), "module 'stuntgres' has no attribute 'nosuch'"
        )

    def test_names_are_the_objects_of_their_modules(self) -> None:
        from stuntgres import _column, _conn_core, _connection_info, _defaults
        from stuntgres import connection, connection_async, cursor, cursor_async
        from stuntgres import _conn_control, _xid, copy, copy_async, server_cursor
        from stuntgres import dbapi20, server_cursor_async, transaction, transaction_async

        pairs = [
            (stuntgres.Connection, connection.Connection),
            (stuntgres.Cursor, cursor.Cursor),
            (stuntgres.AsyncConnection, connection_async.AsyncConnection),
            (stuntgres.AsyncCursor, cursor_async.AsyncCursor),
            (stuntgres.Transaction, transaction.Transaction),
            (stuntgres.AsyncTransaction, transaction_async.AsyncTransaction),
            (stuntgres.Rollback, transaction.Rollback),
            (stuntgres.Column, _column.Column),
            (stuntgres.ConnectionInfo, _connection_info.ConnectionInfo),
            (stuntgres.IsolationLevel, _conn_core.IsolationLevel),
            (stuntgres.Notify, _conn_core.Notify),
            (stuntgres.adapters, _defaults.adapters),
            (stuntgres.STRING, dbapi20.STRING),
            (stuntgres.Binary, dbapi20.Binary),
            (stuntgres.TimestampFromTicks, dbapi20.TimestampFromTicks),
            (stuntgres.Copy, copy.Copy),
            (stuntgres.AsyncCopy, copy_async.AsyncCopy),
            (stuntgres.ServerCursor, server_cursor.ServerCursor),
            (stuntgres.AsyncServerCursor, server_cursor_async.AsyncServerCursor),
            (stuntgres.Xid, _xid.Xid),
            (stuntgres.drop_cluster, _conn_control.drop_cluster),
            (stuntgres.libspq_version, _conn_control.libspq_version),
        ]
        for exported, original in pairs:
            self.assertIs(exported, original)
        self.assertEqual(stuntgres.connect, connection.Connection.connect)
        for name in (
            "Warning", "Error", "InterfaceError", "DatabaseError", "DataError",
            "OperationalError", "IntegrityError", "InternalError",
            "ProgrammingError", "NotSupportedError",
        ):
            self.assertIs(getattr(stuntgres, name), getattr(e, name), name)
            self.assertEqual(getattr(stuntgres, name).__module__, "stuntgres")

    def test_public_classes_say_stuntgres(self) -> None:
        for name in (
            "Connection", "Cursor", "AsyncConnection", "AsyncCursor", "Transaction",
            "AsyncTransaction", "Rollback", "Column", "ConnectionInfo",
        ):
            self.assertEqual(getattr(stuntgres, name).__module__, "stuntgres", name)

    def test_sqlstate_classes_are_installed(self) -> None:
        self.assertEqual(stuntgres.errors.UniqueViolation.sqlstate, "23505")
        self.assertIs(stuntgres.errors.lookup("23505"), e.UniqueViolation)
        self.assertTrue(issubclass(e.UniqueViolation, stuntgres.IntegrityError))
        self.assertEqual(e.Diagnostic.__module__, "stuntgres.errors")

    def test_errors_can_be_pickled(self) -> None:
        from stuntgres._diagnostic import ErrorInfo

        fields = {ord("C"): b"ZZ123", ord("M"): b"boom", ord("n"): b"c1"}
        error = stuntgres.DatabaseError("boom", pgresult=ErrorInfo(fields, b""))
        error.sqlstate = "ZZ123"
        copy = pickle.loads(pickle.dumps(error))
        self.assertIs(type(copy), stuntgres.DatabaseError)
        self.assertEqual((str(copy), copy.sqlstate), ("boom", "ZZ123"))
        self.assertEqual(copy.diag.constraint_name, "c1")
        plain = pickle.loads(pickle.dumps(stuntgres.OperationalError("lost")))
        self.assertIs(type(plain), stuntgres.OperationalError)
        self.assertIsNone(plain.diag.sqlstate)
        named = pickle.loads(pickle.dumps(e.UniqueViolation("dup")))
        self.assertIs(type(named), e.UniqueViolation)

    def test_import_loads_no_library_and_starts_nothing(self) -> None:
        out = in_a_fresh_process(
            "import sys, threading, stuntgres\n"
            "maps = open('/proc/self/maps').read()\n"
            "print('libpq' in maps or 'libspq' in maps, threading.active_count(),\n"
            "      'asyncio' in sys.modules, 'stuntgres._defaults' in sys.modules,\n"
            "      'stuntgres.connection_async' in sys.modules)\n"
        )
        self.assertEqual(out, "False 1 False False False")

    def test_lazy_names(self) -> None:
        out = in_a_fresh_process(
            "import sys, stuntgres\n"
            "a = stuntgres.adapters\n"
            "c = stuntgres.AsyncConnection\n"
            "print('stuntgres._defaults' in sys.modules, 'asyncio' in sys.modules,\n"
            "      'adapters' in vars(stuntgres), c.__name__)\n"
        )
        self.assertEqual(out, "True True True AsyncConnection")
        out = in_a_fresh_process("from stuntgres import *\nprint(AsyncCursor.__name__)")
        self.assertEqual(out, "AsyncCursor")

    def test_errors_module_alone(self) -> None:
        out = in_a_fresh_process(
            "import stuntgres.errors as e\n"
            "print(e.UniqueViolation.__mro__[1].__name__, e.lookup('42P01').__name__)\n"
        )
        self.assertEqual(out, "IntegrityError UndefinedTable")


class ModuleDatabaseTest(support.DatabaseTestCase):
    def test_connect_and_run(self) -> None:
        with stuntgres.connect(self.conninfo) as conn:
            self.assertIs(type(conn), stuntgres.Connection)
            cur = conn.cursor()
            cur.execute("select %s::int + 1 as n, %s as t", (41, "x"))
            description = cur.description
            assert description is not None
            self.assertTrue(description[0].type_code == stuntgres.NUMBER)
            self.assertTrue(description[1].type_code == stuntgres.STRING)
            self.assertEqual(cur.fetchone(), (42, "x"))
            with self.assertRaises(stuntgres.ProgrammingError) as caught:
                cur.execute("select * from nosuch")
            self.assertIsInstance(caught.exception, stuntgres.errors.UndefinedTable)
            self.assertIsInstance(caught.exception, conn.ProgrammingError)
            conn.rollback()
        self.assertTrue(conn.closed)

    def test_global_adapters_configure_new_connections(self) -> None:
        self.assertIs(
            stuntgres.adapters.get_loader(23), stuntgres.adapters.get_loader(23)
        )
        with stuntgres.connect(self.conninfo) as conn:
            self.assertIs(
                conn.adapters.get_loader(23), stuntgres.adapters.get_loader(23)
            )
            self.assertIsNot(conn.adapters, stuntgres.adapters)
