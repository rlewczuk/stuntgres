"""Tests of the state and life cycle shared by the connection classes."""
from __future__ import annotations

import os
import socket
import unittest
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from stuntgres import pq, rows, waiting
from stuntgres._connection_base import BaseConnection
from stuntgres._connection_info import ConnectionInfo
from stuntgres._types import CANCEL_TIMEOUT, NOTIFY_INTERVAL, IsolationLevel
from stuntgres._types import Notify, NotifyWindow
from tests import support


class NamesTest(unittest.TestCase):
    def test_isolation_level(self) -> None:
        self.assertEqual(
            [(level.name, level.value) for level in IsolationLevel],
            [
                ("READ_UNCOMMITTED", 1), ("READ_COMMITTED", 2),
                ("REPEATABLE_READ", 3), ("SERIALIZABLE", 4),
            ],
        )

    def test_notify(self) -> None:
        notify = Notify("chan", "payload", 42)
        self.assertEqual(notify, ("chan", "payload", 42))
        self.assertEqual((notify.channel, notify.payload, notify.pid), notify)

    def test_exceptions_as_attributes(self) -> None:
        for name in (
            "Warning", "Error", "InterfaceError", "DatabaseError", "DataError",
            "OperationalError", "IntegrityError", "InternalError",
            "ProgrammingError", "NotSupportedError",
        ):
            self.assertIs(getattr(BaseConnection, name), getattr(e, name), name)


class WindowTest(unittest.TestCase):
    def test_no_limits(self) -> None:
        window = NotifyWindow(None, None)
        self.assertIs(window.full(), False)
        self.assertEqual(window.interval(), NOTIFY_INTERVAL)
        self.assertEqual(NOTIFY_INTERVAL, 0.1)
        self.assertIs(window.expired, False)
        window.count = 1000
        self.assertIs(window.full(), False)

    def test_stop_after(self) -> None:
        window = NotifyWindow(None, 2)
        self.assertIs(window.full(), False)
        window.count = 2
        self.assertIs(window.full(), True)
        self.assertIs(NotifyWindow(None, 0).full(), True)

    def test_timeout(self) -> None:
        window = NotifyWindow(60.0, None)
        self.assertEqual(window.interval(), NOTIFY_INTERVAL)
        self.assertIs(window.expired, False)
        window = NotifyWindow(0.05, None)
        left = window.interval()
        self.assertGreater(left, 0.0)
        self.assertLessEqual(left, 0.05)
        self.assertIs(window.expired, False)
        window = NotifyWindow(0, None)
        self.assertIs(window.expired, False)
        self.assertEqual(window.interval(), 0.0)
        self.assertIs(window.expired, True)
        self.assertEqual(CANCEL_TIMEOUT, 5.0)


class ConnCoreTest(support.DatabaseTestCase):
    def connect(self, **kwargs: Any) -> Any:
        gen = BaseConnection._connect_gen(self.conninfo, **kwargs)
        conn = waiting.wait_conn(gen, timeout=10)
        self.addCleanup(conn._finish)
        return conn

    def test_new_connection(self) -> None:
        conn = self.connect()
        self.assertIs(type(conn), BaseConnection)
        self.assertIsInstance(conn.pgconn, pq.PGconn)
        self.assertEqual(conn.pgconn.status, pq.ConnStatus.OK)
        self.assertEqual(conn.pgconn.nonblocking, 1)
        self.assertEqual(conn.pgconn.transaction_status, pq.TransactionStatus.IDLE)
        self.assertIs(conn._autocommit, False)
        self.assertIsNone(conn._isolation_level)
        self.assertIsNone(conn._read_only)
        self.assertIsNone(conn._deferrable)
        self.assertIs(conn.row_factory, rows.tuple_row)
        self.assertIsNone(conn.cursor_factory)
        self.assertIs(conn.closed, False)
        self.assertIs(conn.broken, False)
        self.assertIs(conn.connection, conn)
        self.assertEqual(conn._num_transactions, 0)
        self.assertIsNone(conn._tpc)
        self.assertEqual(conn.fileno(), conn.pgconn.socket)
        self.assertIs(self.connect(autocommit=True)._autocommit, True)

    def test_adapters(self) -> None:
        conn = self.connect()
        self.assertIsInstance(conn.adapters, adapt.AdaptersMap)
        self.assertIsNot(conn.adapters, adapt.context_adapters(None))
        self.assertIsNot(conn.adapters, self.connect().adapters)
        self.assertIs(adapt.context_adapters(conn), conn.adapters)
        self.assertIs(adapt.context_pgconn(conn), conn.pgconn)
        self.assertEqual(adapt.context_encoding(conn), "utf-8")

    def test_info(self) -> None:
        conn = self.connect()
        self.assertIsInstance(conn.info, ConnectionInfo)
        given = support.conninfo_dict(self.conninfo)
        self.assertEqual(conn.info.dbname, given["dbname"])

    def test_repr(self) -> None:
        conn = self.connect()
        self.assertRegex(
            repr(conn),
            r"^<stuntgres\._connection_base\.BaseConnection \[open\] at 0x[0-9a-f]+>$",
        )
        conn._finish()
        self.assertRegex(
            repr(conn),
            r"^<stuntgres\._connection_base\.BaseConnection \[closed\] at 0x[0-9a-f]+>$",
        )

    def test_check_open_and_finish(self) -> None:
        conn = self.connect()
        conn._check_open()
        self.assertEqual(conn._codec, "utf-8")
        conn.pgconn.exec_(b"set client_encoding to latin1")
        conn._check_open()
        self.assertEqual(conn._codec, "iso8859-1")
        self.assertGreater(conn._wait_fileno(), 0)
        conn._finish()
        self.assertIs(conn.closed, True)
        self.assertIs(conn.broken, False)
        self.assertEqual(conn._wait_fileno(), -1)
        conn._finish()
        for check in (conn._check_open, conn._check_closed):
            with self.assertRaises(e.OperationalError) as caught:
                check()
            self.assertEqual(str(caught.exception), "the connection is closed")

    def test_check_intrans(self) -> None:
        conn = self.connect()
        conn._check_intrans("autocommit")
        conn.pgconn.exec_(b"begin")
        with self.assertRaises(e.ProgrammingError) as caught:
            conn._check_intrans("autocommit")
        self.assertEqual(
            str(caught.exception),
            "cannot change autocommit inside a transaction"
            " (transaction status INTRANS)",
        )
        conn.pgconn.exec_(b"select 1/0")
        with self.assertRaises(e.ProgrammingError) as caught:
            conn._check_intrans("read_only")
        self.assertEqual(
            str(caught.exception),
            "cannot change read_only inside a transaction"
            " (transaction status INERROR)",
        )
        self.assertEqual(conn._begin_statement(), b"BEGIN")

    def test_assign_is_for_the_public_classes(self) -> None:
        with self.assertRaises(NotImplementedError):
            self.connect()._assign("autocommit", True)

    @support.only_modes("oracle", "server")
    def test_lost_connection_is_broken(self) -> None:
        conn = self.connect()
        peer = socket.socket(fileno=os.dup(conn.fileno()))
        peer.shutdown(socket.SHUT_RDWR)
        peer.close()
        conn.pgconn.exec_(b"select 1")
        self.assertIs(conn.closed, False)
        with self.assertRaises(e.OperationalError) as caught:
            conn._check_open()
        self.assertEqual(str(caught.exception), "the connection is lost")
        self.assertIs(conn.closed, True)
        self.assertIs(conn.broken, True)
        self.assertEqual(conn._wait_fileno(), -1)
        self.assertRegex(repr(conn), r"BaseConnection \[broken\] at 0x")
        conn._finish()
        self.assertIs(conn.broken, False)
        self.assertIs(conn.closed, True)

    def test_failed_connection(self) -> None:
        gen = BaseConnection._connect_gen(
            self.conninfo + " options='-c nosuch_setting=1'"
        )
        with self.assertRaises(e.OperationalError) as caught:
            waiting.wait_conn(gen, timeout=10)
        self.assertIn(
            'unrecognized configuration parameter "nosuch_setting"',
            str(caught.exception),
        )
        self.assertTrue(str(caught.exception).startswith("connection failed: "))
