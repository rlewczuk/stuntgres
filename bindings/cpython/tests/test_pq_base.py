from __future__ import annotations

import os
import types
import unittest

from stuntgres.errors import OperationalError
from stuntgres.pq._pgconn import PGconn


class BaseTest(unittest.TestCase):
    """Exercise connection ownership and composition without a native library."""

    def setUp(self) -> None:
        """Create an independently owned fake connection for each test."""
        self.finished: list[int] = []
        self.lib = types.SimpleNamespace(
            pid=os.getpid(),
            PQfinish=self.finished.append,
            PQsetNoticeReceiver=lambda *args: None,
        )
        self.conn = PGconn(self.lib, 123)
        self.addCleanup(self.conn.finish)

    def test_init(self) -> None:
        """Initialization retains the library and supplies slotted state."""
        self.assertEqual(self.conn.pgconn_ptr, 123)
        self.assertIsNone(self.conn.notice_handler)
        self.assertIsNone(self.conn.notify_handler)
        self.assertIsInstance(self.conn._notice_key, int)
        self.assertIs(self.conn._lib, self.lib)
        self.assertFalse(hasattr(self.conn, "__dict__"))

    def test_ensure(self) -> None:
        """A live pointer is returned and a closed connection has an exact error."""
        self.assertEqual(self.conn._ensure(), 123)
        self.conn.finish()
        with self.assertRaises(OperationalError) as caught:
            self.conn._ensure()
        self.assertEqual(str(caught.exception), "the connection is closed")

    def test_finish_is_idempotent(self) -> None:
        """Explicit release clears the pointer and frees it only once."""
        self.conn.finish()
        self.conn.finish()
        self.assertEqual(self.finished, [123])
        self.assertIsNone(self.conn.pgconn_ptr)

    def test_finalizer(self) -> None:
        """Repeated finalization releases a same-process connection only once."""
        self.conn.__del__()
        self.assertEqual(self.finished, [123])
        self.conn.__del__()
        self.assertEqual(self.finished, [123])

    def test_finalizer_in_another_process(self) -> None:
        """A different PID suppresses finalization but not explicit release."""
        self.lib.pid = os.getpid() + 1
        self.conn.__del__()
        self.assertEqual(self.finished, [])
        self.assertEqual(self.conn.pgconn_ptr, 123)
        self.conn.finish()
        self.assertEqual(self.finished, [123])

    def test_repr(self) -> None:
        """The representation identifies a pq connection and its address."""
        self.assertTrue(repr(self.conn).startswith("<stuntgres.pq.PGconn at 0x"))
