from __future__ import annotations

import ctypes
import os
import time
import unittest
from unittest import mock

from stuntgres import errors
from stuntgres.pq import PGconn, PGnotify
from stuntgres.pq._ffi import PGnotify_struct
from tests import support


class NotifyTest(support.DatabaseTestCase):
    """Check notification values and delivery against the database oracle."""

    def setUp(self) -> None:
        """Acquire an isolated listener connection."""
        super().setUp()
        self.conn = self._connect()

    def _connect(self) -> PGconn:
        conn = PGconn.connect(self.conninfo.encode())
        self.addCleanup(conn.finish)
        return conn

    def _exec(self, conn: PGconn, sql: bytes, tag: bytes) -> None:
        result = conn.exec_(sql)
        self.assertIsNotNone(result)
        assert result is not None
        try:
            self.assertEqual(result.command_status, tag)
        finally:
            result.clear()

    def test_none(self) -> None:
        """A fresh connection has no queued notification."""
        self.assertIsNone(self.conn.notifies())

    def test_self_notify(self) -> None:
        """Self delivery copies the channel, payload and sender identity."""
        self._exec(self.conn, b"listen ch1", b"LISTEN")
        self._exec(self.conn, b"notify ch1, 'payload one'", b"NOTIFY")
        self.assertEqual(self.conn.notifies(),
                         PGnotify(b"ch1", self.conn.backend_pid, b"payload one"))
        self.assertIsNone(self.conn.notifies())

    def test_no_payload(self) -> None:
        """An omitted payload is empty bytes."""
        self._exec(self.conn, b"listen ch1", b"LISTEN")
        self._exec(self.conn, b"notify ch1", b"NOTIFY")
        notification = self.conn.notifies()
        self.assertIsNotNone(notification)
        assert notification is not None
        self.assertEqual(notification.extra, b"")

    def test_from_another_session(self) -> None:
        """Explicit input consumption exposes the other session's message."""
        self._exec(self.conn, b"listen ch1", b"LISTEN")
        other = self._connect()
        self._exec(other, b"notify ch1, 'from two'", b"NOTIFY")
        support.wait_readable(self.conn.socket)
        self.conn.consume_input()
        self.assertEqual(self.conn.notifies(),
                         PGnotify(b"ch1", other.backend_pid, b"from two"))

    def test_order(self) -> None:
        """Distinct transaction payloads arrive in send order without extras."""
        self._exec(self.conn, b"listen ch1", b"LISTEN")
        other = self._connect()
        self._exec(other, b"select pg_notify('ch1', 'a'), pg_notify('ch1', 'b')",
                   b"SELECT 1")
        extras: list[bytes] = []
        deadline = time.monotonic() + 10.0
        while len(extras) < 2:
            remaining = deadline - time.monotonic()
            self.assertGreater(remaining, 0)
            support.wait_readable(self.conn.socket, remaining)
            self.conn.consume_input()
            while (notification := self.conn.notifies()) is not None:
                extras.append(notification.extra)
        self.assertEqual(extras, [b"a", b"b"])

    def test_unlisten(self) -> None:
        """Removing the listener prevents later delivery."""
        self._exec(self.conn, b"listen ch1", b"LISTEN")
        self._exec(self.conn, b"unlisten ch1", b"UNLISTEN")
        other = self._connect()
        self._exec(other, b"notify ch1", b"NOTIFY")
        self._exec(self.conn, b"select 1", b"SELECT 1")
        self.assertIsNone(self.conn.notifies())

    def test_closed(self) -> None:
        """A closed listener raises the exact connection guard error."""
        self.conn.finish()
        with self.assertRaisesRegex(errors.OperationalError,
                                    r"\Athe connection is closed\Z"):
            self.conn.notifies()


class NotifyUnitTest(unittest.TestCase):
    """Witness notification ownership without loading a native library."""

    def setUp(self) -> None:
        """Build an owned fake connection and mutable native backing storage."""
        self.lib = mock.Mock(pid=os.getpid())
        self.conn = PGconn(self.lib, 1)
        self.addCleanup(self.conn.finish)
        self.handler = mock.Mock()
        self.conn.notify_handler = self.handler
        self.channel = ctypes.create_string_buffer(b"ch1")
        self.payload = ctypes.create_string_buffer(b"payload one")
        self.native = PGnotify_struct(
            ctypes.cast(self.channel, ctypes.c_char_p), 321,
            ctypes.cast(self.payload, ctypes.c_char_p), None)
        self.ptr = ctypes.pointer(self.native)
        self.lib.PQnotifies.return_value = self.ptr

    def test_null(self) -> None:
        """A null queue is normal and owns nothing to release."""
        self.lib.PQnotifies.return_value = ctypes.POINTER(PGnotify_struct)()
        self.assertIsNone(self.conn.notifies())
        self.lib.PQnotifies.assert_called_once_with(1)
        self.lib.PQfreemem.assert_not_called()
        self.lib.PQconsumeInput.assert_not_called()
        self.handler.assert_not_called()

    def test_copy_and_free(self) -> None:
        """Free the original pointer once after copying both native strings."""
        def release(ptr: object) -> None:
            self.assertIs(ptr, self.ptr)
            self.channel.value = b"xxx"
            self.payload.value = b"xxxxxxxxxxx"

        self.lib.PQfreemem.side_effect = release
        notification = self.conn.notifies()
        self.assertEqual(notification, PGnotify(b"ch1", 321, b"payload one"))
        self.lib.PQnotifies.assert_called_once_with(1)
        self.lib.PQfreemem.assert_called_once_with(self.ptr)
        self.lib.PQconsumeInput.assert_not_called()
        self.handler.assert_not_called()

    def test_constructor_failure_frees(self) -> None:
        """Failure while building the Python value still releases ownership."""
        with mock.patch("stuntgres.pq._pgconn_notify.PGnotify",
                        side_effect=ValueError("construction failed")):
            with self.assertRaisesRegex(ValueError, r"\Aconstruction failed\Z"):
                self.conn.notifies()
        self.lib.PQfreemem.assert_called_once_with(self.ptr)
        self.assertIs(self.lib.PQfreemem.call_args.args[0], self.ptr)

    def test_closed_before_native(self) -> None:
        """Reject a closed connection before asking native code for a pointer."""
        self.conn.finish()
        with self.assertRaisesRegex(errors.OperationalError,
                                    r"\Athe connection is closed\Z"):
            self.conn.notifies()
        self.lib.PQnotifies.assert_not_called()
        self.lib.PQfreemem.assert_not_called()
