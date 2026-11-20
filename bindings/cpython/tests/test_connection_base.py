"""Tests of the composed base class and of the files handed to later parts."""
from __future__ import annotations

import gc
import unittest
import warnings

from stuntgres import _features, pq, waiting
from stuntgres._conn_core import ConnCore
from stuntgres._connection_base import BaseConnection, IsolationLevel, Notify
from tests import support


class CompositionTest(unittest.TestCase):
    def test_bases(self) -> None:
        names = [cls.__name__ for cls in BaseConnection.__mro__]
        self.assertEqual(
            names,
            [
                "BaseConnection", "BaseConnectionFeatures", "CancelMixin",
                "NotifyMixin", "NoticesMixin", "TxnOptionsMixin", "ExecMixin",
                "ConnCore", "object",
            ],
        )

    def test_exports(self) -> None:
        from stuntgres import _conn_core, _connection_base

        self.assertEqual(
            _connection_base.__all__,
            ["BaseConnection", "ConnCore", "IsolationLevel", "Notify"],
        )
        self.assertIs(IsolationLevel, _conn_core.IsolationLevel)
        self.assertIs(Notify, _conn_core.Notify)

    def test_features_stub(self) -> None:
        self.assertEqual(_features.__all__, [])
        for name in (
            "BaseConnectionFeatures", "ConnectionFeatures", "AsyncConnectionFeatures",
            "BaseCursorFeatures", "CursorFeatures", "AsyncCursorFeatures",
        ):
            cls = getattr(_features, name)
            self.assertEqual(cls.__bases__, (object,), name)


class BaseConnectionTest(support.DatabaseTestCase):
    def test_connect(self) -> None:
        gen = BaseConnection._connect_gen(self.conninfo, autocommit=True)
        conn = waiting.wait_conn(gen, timeout=10)
        self.addCleanup(conn._finish)
        self.assertIs(type(conn), BaseConnection)
        self.assertIsInstance(conn, ConnCore)
        self.assertIs(conn._autocommit, True)
        self.assertIs(conn.closed, False)
        self.assertEqual(conn._begin_statement(), b"BEGIN")

    def test_unclosed_connection_warns(self) -> None:
        gen = BaseConnection._connect_gen(self.conninfo)
        conn = waiting.wait_conn(gen, timeout=10)
        pgconn = conn.pgconn
        with warnings.catch_warnings(record=True) as caught:
            warnings.simplefilter("always")
            del conn
            gc.collect()
        pgconn.finish()
        self.assertEqual(len(caught), 1)
        self.assertIs(caught[0].category, ResourceWarning)
        self.assertRegex(
            str(caught[0].message),
            r"^<stuntgres\._connection_base\.BaseConnection \[open\] at 0x[0-9a-f]+>"
            r" was deleted while still open: close it or use it in a 'with'"
            r" statement$",
        )

    def test_closed_connection_does_not_warn(self) -> None:
        gen = BaseConnection._connect_gen(self.conninfo)
        conn = waiting.wait_conn(gen, timeout=10)
        conn._finish()
        with warnings.catch_warnings(record=True) as caught:
            warnings.simplefilter("always")
            del conn
            gc.collect()
        self.assertEqual(caught, [])

    def test_handlers_do_not_keep_the_connection_alive(self) -> None:
        gen = BaseConnection._connect_gen(self.conninfo)
        conn = waiting.wait_conn(gen, timeout=10)
        pgconn = conn.pgconn
        conn._finish()
        del conn
        gc.collect()
        self.assertIsNotNone(pgconn.notice_handler)
        pgconn.notice_handler(None)
        pgconn.notify_handler(pq.PGnotify(b"c", 1, b""))
