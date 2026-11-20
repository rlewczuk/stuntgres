from __future__ import annotations

import gc
import threading
import time
import weakref

from stuntgres import errors
from stuntgres.pq import DiagnosticField, ExecStatus, PGcancel, PGconn, PGresult
from tests import support


class CancelTest(support.DatabaseTestCase):
    """Exercise independent cancel handles and exact cancellation diagnostics."""

    def _connect(self) -> PGconn:
        started = time.monotonic()
        self.addCleanup(self._assert_budget, started)
        conn = PGconn.connect(self.conninfo.encode())
        self.addCleanup(conn.finish)
        return conn

    def _assert_budget(self, started: float) -> None:
        self.assertLess(time.monotonic() - started, 10.0)

    def _cancel(self, conn: PGconn) -> PGcancel:
        cancel = conn.get_cancel()
        self.addCleanup(cancel.free)
        return cancel

    def _result(self, result: PGresult | None) -> PGresult:
        self.assertIsNotNone(result)
        assert result is not None
        self.addCleanup(result.clear)
        return result

    def _assert_cancelled(self, result: PGresult) -> None:
        self.assertEqual(result.status, ExecStatus.FATAL_ERROR)
        self.assertEqual(result.error_field(DiagnosticField.SQLSTATE), b"57014")
        self.assertEqual(
            result.error_field(DiagnosticField.MESSAGE_PRIMARY),
            b"canceling statement due to user request",
        )

    def test_cancel_running(self) -> None:
        """Repeat requests until the running statement reports cancellation."""
        conn = self._connect()
        cancel = self._cancel(conn)
        conn.send_query(b"select pg_sleep(30)")
        deadline = time.monotonic() + 10.0
        while True:
            remaining = deadline - time.monotonic()
            self.assertGreater(remaining, 0.0, "cancellation deadline expired")
            cancel.cancel()
            remaining = deadline - time.monotonic()
            self.assertGreater(remaining, 0.0, "cancellation deadline expired")
            if support.is_readable(conn.socket, min(0.05, remaining)):
                break
        self._assert_cancelled(self._result(conn.get_result()))
        self.assertIsNone(conn.get_result())
        self.assertEqual(conn.transaction_status, 0)

    def test_cancel_when_idle(self) -> None:
        """An idle cancellation leaves the next statement unaffected."""
        conn = self._connect()
        cancel = self._cancel(conn)
        self.assertIsNone(cancel.cancel())
        result = self._result(conn.exec_(b"select 1"))
        self.assertEqual(result.status, ExecStatus.TUPLES_OK)

    def test_free(self) -> None:
        """Free is idempotent and a freed handle rejects cancellation."""
        conn = self._connect()
        cancel = self._cancel(conn)
        self.assertIsNone(cancel.free())
        self.assertIsNone(cancel.free())
        with self.assertRaises(errors.OperationalError) as caught:
            cancel.cancel()
        self.assertEqual(str(caught.exception), "the cancel object is freed")

    def test_cancel_from_another_thread(self) -> None:
        """Cancel concurrently with blocking result collection, then join."""
        conn = self._connect()
        cancel = self._cancel(conn)
        done = threading.Event()
        failures: list[BaseException] = []
        deadline = time.monotonic() + 10.0

        def run_cancel() -> None:
            try:
                while not done.wait(0.05):
                    if time.monotonic() >= deadline:
                        raise AssertionError("cancellation worker deadline expired")
                    cancel.cancel()
            except BaseException as exc:
                failures.append(exc)
            finally:
                done.set()

        worker = threading.Thread(target=run_cancel)

        def stop_worker() -> None:
            done.set()
            if worker.ident is not None:
                worker.join(timeout=10.0)
            self.assertFalse(worker.is_alive(), "cancellation worker did not stop")
            self.assertEqual(failures, [])

        self.addCleanup(stop_worker)
        try:
            conn.send_query(b"select pg_sleep(30)")
            worker.start()
            self._assert_cancelled(self._result(conn.get_result()))
        finally:
            stop_worker()
        self.assertIsNone(conn.get_result())

    def test_survives_finish(self) -> None:
        """The independent handle remains usable after its connection closes."""
        conn = self._connect()
        cancel = self._cancel(conn)
        conn.finish()
        self.assertIsNone(cancel.cancel())
        self.assertIsNone(cancel.free())

    def test_closed(self) -> None:
        """A finished connection cannot create a cancellation handle."""
        conn = self._connect()
        conn.finish()
        with self.assertRaises(errors.OperationalError) as caught:
            conn.get_cancel()
        self.assertEqual(str(caught.exception), "the connection is closed")

    def test_finalizer(self) -> None:
        """Collect an unfreed handle without retaining it through cleanup."""
        conn = self._connect()
        cancel = conn.get_cancel()
        ref = weakref.ref(cancel)
        del cancel
        gc.collect()
        self.assertIsNone(ref())
