"""Tests of cancel() and of the way out of an interrupted wait."""
from __future__ import annotations

import gc
import logging
import signal
import threading
from typing import Any, Callable

from stuntgres import _gentypes
from stuntgres import connection as connection_module
from stuntgres import errors as e
from stuntgres import pq
from stuntgres.connection import Connection
from tests.dbapi_util import ConnTestCase, run, status

SLEEP = "do $$ begin raise notice 'started'; perform pg_sleep(30); end $$"


def announcing(inner: Any, seen: list[bool], started: threading.Event) -> Any:
    """Forward to `inner`; set `started` once the statement is known to run.

    The event is set from generator code, never inside the notice callback,
    where a KeyboardInterrupt would be logged and dropped.
    """
    try:
        wanted = next(inner)
        while True:
            if seen:
                started.set()
            wanted = inner.send((yield wanted))
    except StopIteration as stop:
        return stop.value
    finally:
        inner.close()


class Announcing(Connection):
    """A connection that tells a helper thread when its statement runs."""

    def prepare(self) -> None:
        self.seen: list[bool] = []
        self.started = threading.Event()
        # Remember that a notice came, not the notice: its result is borrowed.
        self.pgconn.notice_handler = lambda result: self.seen.append(True)

    def wait(self, gen: Any, interval: float | None = None) -> Any:
        return super().wait(announcing(gen, self.seen, self.started), interval)


def live(cls: type) -> int:
    gc.collect()
    return sum(1 for obj in gc.get_objects() if type(obj) is cls)


class CancelTest(ConnTestCase):
    def announcing_connection(self, **kwargs: Any) -> Announcing:
        conn = Announcing.connect(self.conninfo, **kwargs)
        self.addCleanup(conn.close)
        conn.prepare()
        return conn

    def helper(self, conn: Announcing, action: Callable[[], None]) -> None:
        """Run `action` in a thread once the statement of `conn` runs."""

        def body() -> None:
            if conn.started.wait(10):
                action()

        thread = threading.Thread(target=body)
        thread.start()
        self.addCleanup(thread.join)

    def interrupt_main(self) -> None:
        signal.pthread_kill(threading.main_thread().ident or 0, signal.SIGINT)

    def need_main_thread(self) -> None:
        if threading.current_thread() is not threading.main_thread():
            self.skipTest("signals are delivered to the main thread")
        previous = signal.signal(signal.SIGINT, signal.default_int_handler)
        self.addCleanup(signal.signal, signal.SIGINT, previous)

    def test_cancel_with_nothing_running(self) -> None:
        conn = self.connect(autocommit=True)
        conn.cancel()
        conn.cancel_safe()
        conn.cancel_safe(timeout=1.0)
        self.assertEqual(run(conn, "select 1"), [(b"1",)])
        conn.close()
        conn.cancel()
        conn.cancel_safe()

    def test_cancel_from_another_thread(self) -> None:
        conn = self.announcing_connection(autocommit=True)
        self.helper(conn, conn.cancel)
        with self.assertRaises(e.OperationalError) as caught:
            run(conn, SLEEP)
        error = caught.exception
        self.assertEqual(type(error).__name__, "QueryCanceled")
        self.assertEqual(error.sqlstate, "57014")
        self.assertEqual(
            error.diag.message_primary, "canceling statement due to user request"
        )
        self.assertEqual(status(conn), "IDLE")
        self.assertIs(conn.lock.locked(), False)
        self.assertEqual(run(conn, "select 1"), [(b"1",)])

    def test_keyboard_interrupt_in_autocommit(self) -> None:
        self.need_main_thread()
        conn = self.announcing_connection(autocommit=True)
        results, handles = live(pq.PGresult), live(pq.PGcancel)
        self.helper(conn, self.interrupt_main)
        with self.assertRaises(KeyboardInterrupt):
            run(conn, SLEEP)
        self.assertIs(conn.closed, False)
        self.assertEqual(status(conn), "IDLE")
        self.assertIs(conn.lock.locked(), False)
        self.assertEqual(live(pq.PGresult), results)
        self.assertEqual(live(pq.PGcancel), handles)
        self.assertEqual(run(conn, "select 1"), [(b"1",)])

    def test_keyboard_interrupt_in_a_transaction(self) -> None:
        self.need_main_thread()
        conn = self.announcing_connection()
        run(conn, "create table t (id int)")
        self.helper(conn, self.interrupt_main)
        with self.assertRaises(KeyboardInterrupt):
            run(conn, SLEEP)
        self.assertEqual(status(conn), "INERROR")
        with self.assertRaises(e.InternalError) as caught:
            run(conn, "select 1")
        self.assertEqual(caught.exception.sqlstate, "25P02")
        conn.rollback()
        self.assertEqual(status(conn), "IDLE")
        count = "select count(*) from pg_class where relname = 't'"
        self.assertEqual(run(conn, count), [(b"0",)])

    def test_statement_that_cannot_be_ended_closes_the_connection(self) -> None:
        self.need_main_thread()
        conn = self.announcing_connection(autocommit=True)

        def never() -> Any:
            while True:
                yield _gentypes.Wait.R

        conn._cancel_gen = never  # type: ignore[method-assign]
        self.addCleanup(setattr, connection_module, "CANCEL_TIMEOUT", 5.0)
        connection_module.CANCEL_TIMEOUT = 0.2
        self.helper(conn, self.interrupt_main)
        with self.assertLogs("stuntgres", logging.WARNING) as logs:
            with self.assertRaises(KeyboardInterrupt):
                run(conn, SLEEP)
        self.assertEqual(
            [record.getMessage() for record in logs.records],
            [
                "cannot end the interrupted statement (WaitTimeout: timeout"
                " expired): closing the connection"
            ],
        )
        self.assertIs(conn.closed, True)
        self.assertIs(conn.broken, True)
        self.assertIs(conn.lock.locked(), False)
        with self.assertRaises(e.OperationalError) as caught:
            run(conn, "select 1")
        self.assertEqual(str(caught.exception), "the connection is lost")
        conn.close()
        self.assertIs(conn.broken, False)

    def test_interrupt_when_the_statement_already_ended(self) -> None:
        conn = self.connect(autocommit=True)
        run(conn, "select 1")
        with conn.lock:
            conn.wait(conn._cancel_gen())
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(run(conn, "select 2"), [(b"2",)])
