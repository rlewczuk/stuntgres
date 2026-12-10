from __future__ import annotations

import gc
import os
import tempfile
import threading
import unittest
import weakref
from typing import Any
from unittest import mock

from stuntgres.pq import DiagnosticField, ExecStatus, PGconn, PGresult
from stuntgres.pq import _notices
from tests import support

NOTICE = b"drop table if exists nosuch_table"
DROP_RECORD = (
    "NONFATAL_ERROR", b"NOTICE", b"NOTICE", b"00000",
    b'table "nosuch_table" does not exist, skipping',
    b'NOTICE:  table "nosuch_table" does not exist, skipping\n',
)


def _diagnostics(result: PGresult) -> tuple[Any, ...]:
    return (ExecStatus(result.status).name, *(result.error_field(field) for field in (
        DiagnosticField.SEVERITY, DiagnosticField.SEVERITY_NONLOCALIZED,
        DiagnosticField.SQLSTATE, DiagnosticField.MESSAGE_PRIMARY,
    )), result.error_message)


def _finish_weak(ref: weakref.ReferenceType[PGconn]) -> None:
    conn = ref()
    if conn is not None:
        conn.finish()


class NoticesTest(support.DatabaseTestCase):
    """Witness synchronous notices and native result lifetimes on each backend."""

    def _connection(self) -> PGconn:
        conn = PGconn.connect(self.conninfo.encode())
        self.addCleanup(conn.finish)
        return conn

    def _result(self, result: PGresult | None) -> PGresult:
        self.assertIsNotNone(result)
        assert result is not None
        self.addCleanup(result.clear)
        return result

    def _command(self, conn: PGconn, sql: bytes = NOTICE) -> PGresult:
        result = self._result(conn.exec_(sql))
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        return result

    def test_notice(self) -> None:
        """Capture the independently recorded missing-table diagnostic."""
        conn, seen = self._connection(), []
        conn.notice_handler = lambda result: seen.append(_diagnostics(result))
        self.assertEqual(self._command(conn).command_status, b"DROP TABLE")
        self.assertEqual(seen, [DROP_RECORD])

    def test_notice_and_warning(self) -> None:
        """Preserve ordered severities and exact formatted detail and hint."""
        conn, seen = self._connection(), []
        conn.notice_handler = lambda result: seen.append(_diagnostics(result))
        result = self._command(conn, (
            b"do $$ begin raise notice 'hello %', 42; raise warning 'careful' "
            b"using detail = 'dt', hint = 'hn'; end $$"
        ))
        self.assertEqual(result.command_status, b"DO")
        self.assertEqual(seen, [
            ("NONFATAL_ERROR", b"NOTICE", b"NOTICE", b"00000",
             b"hello 42", b"NOTICE:  hello 42\n"),
            ("NONFATAL_ERROR", b"WARNING", b"WARNING", b"01000",
             b"careful", b"WARNING:  careful\nDETAIL:  dt\nHINT:  hn\n"),
        ])

    def test_result_is_cleared_after_the_handler(self) -> None:
        """Retained borrowed wrappers cannot access freed native notice data."""
        conn, seen = self._connection(), []
        conn.notice_handler = seen.append
        self._command(conn)
        self.assertEqual(len(seen), 1)
        self.assertIsNone(seen[0].pgresult_ptr)
        self.assertEqual(seen[0].error_message, b"")
        self.assertIsNone(seen[0].error_field(DiagnosticField.SQLSTATE))

    def test_no_handler(self) -> None:
        """A missing Python handler suppresses libpq's default fd2 output."""
        conn = self._connection()
        conn.notice_handler = None
        with tempfile.TemporaryFile() as capture:
            saved = os.dup(2)
            try:
                os.dup2(capture.fileno(), 2)
                self._command(conn)
            finally:
                try:
                    os.dup2(saved, 2)
                finally:
                    os.close(saved)
            capture.seek(0)
            self.assertEqual(capture.read(), b"")

    def test_handler_raises(self) -> None:
        """ValueError is logged exactly once without failing execution."""
        conn = self._connection()

        def handler(result: PGresult) -> None:
            raise ValueError("boom")

        conn.notice_handler = handler
        with self.assertLogs("stuntgres", level="ERROR") as logs:
            self._command(conn)
        self.assertEqual(len(logs.records), 1)
        record = logs.records[0]
        self.assertEqual((record.name, record.levelname), ("stuntgres", "ERROR"))
        self.assertEqual(record.getMessage(), "error in notice handler: boom")
        self.assertIs(record.exc_info[0], ValueError)

    def test_handler_raises_keyboard_interrupt(self) -> None:
        """KeyboardInterrupt remains inside the callback boundary."""
        conn = self._connection()

        def handler(result: PGresult) -> None:
            raise KeyboardInterrupt()

        conn.notice_handler = handler
        with self.assertLogs("stuntgres", level="ERROR") as logs:
            self._command(conn)
        self.assertEqual(len(logs.records), 1)
        self.assertIs(logs.records[0].exc_info[0], KeyboardInterrupt)
        result = self._result(conn.exec_(b"select 1"))
        self.assertEqual(result.status, ExecStatus.TUPLES_OK)
        self.assertEqual(result.get_value(0, 0), b"1")

    def test_handlers_are_per_connection(self) -> None:
        """One connection's handler never receives another's notices."""
        first, second, seen = self._connection(), self._connection(), []
        first.notice_handler = seen.append
        self._command(second)
        self.assertEqual(seen, [])

    def test_handler_may_use_another_connection(self) -> None:
        """Handlers run synchronously and may query a different connection."""
        first, second, seen = self._connection(), self._connection(), []

        def handler(notice: PGresult) -> None:
            result = second.exec_(b"select 7")
            assert result is not None
            try:
                seen.append((threading.current_thread() is threading.main_thread(),
                             result.get_value(0, 0)))
            finally:
                result.clear()

        first.notice_handler = handler
        self._command(first)
        self.assertEqual(seen, [(True, b"7")])

    def test_connection_is_not_kept_alive(self) -> None:
        """Neither the receiver registry nor an owned result retains a connection."""
        conn = PGconn.connect(self.conninfo.encode())
        ref, key = weakref.ref(conn), conn._notice_key
        self.addCleanup(_finish_weak, ref)
        kept = self._result(conn.exec_(b"select 1 as x"))
        del conn
        gc.collect()
        self.assertIsNone(ref())
        self.assertNotIn(key, _notices._connections)
        self.assertIsNotNone(kept.pgresult_ptr)
        self.assertEqual(kept.get_value(0, 0), b"1")

    def test_late_notice_through_a_surviving_result(self) -> None:
        """Copied raw notice hooks safely drop notices after connection collection."""
        conn, seen = PGconn.connect(self.conninfo.encode()), []
        conn.notice_handler = seen.append
        ref, key = weakref.ref(conn), conn._notice_key
        self.addCleanup(_finish_weak, ref)
        kept = self._result(conn.exec_(b"select 1 as x"))
        del conn
        gc.collect()
        self.assertIsNone(ref())
        self.assertNotIn(key, _notices._connections)
        with self.assertNoLogs("stuntgres"):
            self.assertIsNone(kept._lib.PQgetvalue(kept.pgresult_ptr, 99, 0))
        self.assertEqual(seen, [])
        self.assertIsNone(kept.get_value(99, 0))

    def test_finish_unregisters(self) -> None:
        """Explicit finish removes registration and remains idempotent."""
        conn = self._connection()
        key = conn._notice_key
        self.assertIn(key, _notices._connections)
        conn.finish()
        self.assertNotIn(key, _notices._connections)
        conn.finish()

    def test_worker_thread(self) -> None:
        """Deliver on the worker and propagate all worker failures to this thread."""
        seen, failures = [], []

        def worker() -> None:
            conn = None
            try:
                conn = PGconn.connect(self.conninfo.encode())
                conn.notice_handler = lambda result: seen.append(
                    threading.current_thread().name)
                result = conn.exec_(NOTICE)
                assert result is not None
                try:
                    self.assertEqual(result.status, ExecStatus.COMMAND_OK)
                finally:
                    result.clear()
            except BaseException as exc:
                failures.append(exc.with_traceback(None))
            finally:
                if conn is not None:
                    try:
                        conn.finish()
                    except BaseException as exc:
                        failures.append(exc.with_traceback(None))

        thread = threading.Thread(target=worker, name="worker-1", daemon=True)
        thread.start()
        thread.join(10)
        self.assertFalse(thread.is_alive(), "notice worker did not finish")
        if failures:
            raise failures[0]
        self.assertEqual(seen, ["worker-1"])


class _Connection:
    def __init__(self) -> None:
        self._lib = mock.Mock()
        self.pgconn_ptr = 123
        self.notice_handler: Any = None


class _BorrowedResult:
    def __init__(self, ptr: int) -> None:
        self.pgresult_ptr: int | None = ptr

    def detach(self) -> None:
        self.pgresult_ptr = None


class NoticesUnitTest(unittest.TestCase):
    """Exercise callback boundaries without handing fake pointers to native code."""

    def _register(self, conn: _Connection) -> int:
        key = _notices.register(conn)
        self.addCleanup(_notices.unregister, key)
        return key

    def test_registration(self) -> None:
        """Registration uses monotonic integers, one receiver and weak targets."""
        first, second = _Connection(), _Connection()
        one, two = self._register(first), self._register(second)
        self.assertIs(type(one), int)
        self.assertIs(type(two), int)
        self.assertGreater(one, 0)
        self.assertGreater(two, one)
        for conn, key in ((first, one), (second, two)):
            conn._lib.PQsetNoticeReceiver.assert_called_once_with(
                conn.pgconn_ptr, _notices.receiver, key)
        ref = weakref.ref(first)
        del first
        gc.collect()
        self.assertIsNone(ref())
        self.assertIsNone(_notices._connections[one]())
        _notices.unregister(one)
        _notices.unregister(one)
        self.assertNotIn(one, _notices._connections)

    def test_silent_drops(self) -> None:
        """Unknown keys, dead targets, null results and absent handlers are silent."""
        conn, dead = _Connection(), _Connection()
        key, dead_key = self._register(conn), self._register(dead)
        del dead
        gc.collect()
        conn.notice_handler = mock.Mock()
        with mock.patch.object(_notices, "PGresult") as wrap:
            with self.assertNoLogs("stuntgres"):
                for arg, pointer in ((None, 456), (0, 456), (dead_key, 456),
                                     (key, None)):
                    self.assertIsNone(_notices._receive(arg, pointer))
                conn.notice_handler.assert_not_called()
                conn.notice_handler = None
                self.assertIsNone(_notices._receive(key, 456))
            wrap.assert_not_called()

    def test_borrowed_and_exception_boundaries(self) -> None:
        """Invalidate borrowed wrappers and contain handler and logger failures."""
        conn = _Connection()
        key = self._register(conn)
        for error in (None, SystemExit("stop")):
            borrowed = _BorrowedResult(456)
            handler = mock.Mock(side_effect=error)
            conn.notice_handler = handler
            with mock.patch.object(_notices, "PGresult", return_value=borrowed) as wrap:
                with mock.patch.object(_notices.logger, "error") as log:
                    self.assertIsNone(_notices._receive(key, 456))
                wrap.assert_called_once_with(conn._lib, 456, owned=False)
            handler.assert_called_once_with(borrowed)
            self.assertIsNone(borrowed.pgresult_ptr)
            if error is None:
                log.assert_not_called()
            else:
                log.assert_called_once_with(
                    "error in notice handler: %s", error, exc_info=error)
        for failure in (SystemExit("logging"), KeyboardInterrupt()):
            borrowed = _BorrowedResult(456)
            with mock.patch.object(_notices, "PGresult", return_value=borrowed):
                with mock.patch.object(_notices.logger, "error", side_effect=failure):
                    self.assertIsNone(_notices._receive(key, 456))
            self.assertIsNone(borrowed.pgresult_ptr)
        error = KeyboardInterrupt()
        with mock.patch.object(_notices, "PGresult", side_effect=error):
            with mock.patch.object(_notices.logger, "error") as log:
                self.assertIsNone(_notices._receive(key, 456))
            log.assert_called_once_with(
                "error in notice handler: %s", error, exc_info=error)
