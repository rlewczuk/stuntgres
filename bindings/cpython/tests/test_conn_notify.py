"""Tests of notifications: notifies() and the notify handlers."""
from __future__ import annotations

import logging
import threading
import time
from typing import Any

from stuntgres import errors as e
from stuntgres._conn_core import Notify
from tests import support
from tests.dbapi_util import ConnTestCase, run


class NotifyTest(ConnTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.listener = self.connect(autocommit=True)
        self.sender = self.connect(autocommit=True)
        run(self.listener, "listen chan")
        self.pid = self.sender.info.backend_pid

    def take(self, **kwargs: Any) -> list[Notify]:
        return list(self.listener.notifies(**kwargs))

    def test_nothing_arrived(self) -> None:
        self.assertEqual(self.take(timeout=0), [])
        started = time.monotonic()
        self.assertEqual(self.take(timeout=0.2), [])
        elapsed = time.monotonic() - started
        self.assertGreaterEqual(elapsed, 0.2)
        self.assertLess(elapsed, 5.0)
        self.assertIs(self.listener.lock.locked(), False)

    def test_arrives_while_idle(self) -> None:
        run(self.sender, "notify chan, 'one'")
        support.wait_readable(self.listener.fileno())
        self.assertEqual(list(self.listener._notify_backlog), [])
        got = self.take(timeout=10, stop_after=1)
        self.assertEqual(got, [Notify("chan", "one", self.pid)])
        self.assertIs(type(got[0]), Notify)

    def test_stop_after_leaves_the_rest(self) -> None:
        run(
            self.sender,
            "notify chan, 'two'; notify chan, 'three';"
            " select pg_notify('chan', 'four')",
        )
        payloads = [n.payload for n in self.take(timeout=10, stop_after=1)]
        self.assertEqual(payloads, ["two"])
        payloads = [n.payload for n in self.take(timeout=10, stop_after=2)]
        self.assertEqual(payloads, ["three", "four"])
        self.assertEqual(self.take(timeout=0), [])
        self.assertEqual(self.take(timeout=10, stop_after=0), [])

    def test_received_during_another_statement(self) -> None:
        run(self.sender, "notify chan, 'five'")
        support.wait_readable(self.listener.fileno())
        self.assertEqual(run(self.listener, "select 1"), [(b"1",)])
        self.assertEqual(
            list(self.listener._notify_backlog), [Notify("chan", "five", self.pid)]
        )
        self.assertEqual(self.take(timeout=0), [Notify("chan", "five", self.pid)])
        self.assertEqual(self.take(timeout=0), [])

    def test_own_notifications_and_payloads(self) -> None:
        listener = self.listener
        own = listener.info.backend_pid
        run(listener, "notify chan")
        run(listener, "select pg_notify('chan', 'za\u017c\u00f3\u0142\u0107')")
        self.assertEqual(
            self.take(timeout=0),
            [
                Notify("chan", "", own),
                Notify("chan", "za\u017c\u00f3\u0142\u0107", own),
            ],
        )

    def test_the_loop_body_may_use_the_connection(self) -> None:
        run(self.sender, "notify chan, 'six'")
        answers = []
        for notify in self.listener.notifies(timeout=10, stop_after=1):
            answers.append((notify.payload, run(self.listener, "select 2")))
        self.assertEqual(answers, [("six", [(b"2",)])])

    def test_delivered_at_commit(self) -> None:
        sender = self.sender
        sender.autocommit = False
        run(sender, "notify chan, 'seven'")
        self.assertEqual(self.take(timeout=0.2), [])
        sender.commit()
        self.assertEqual(
            self.take(timeout=10, stop_after=1), [Notify("chan", "seven", self.pid)]
        )

    def test_handlers(self) -> None:
        listener = self.listener
        got: list[Notify] = []

        def bad(notify: Notify) -> None:
            raise ValueError("boom")

        listener.add_notify_handler(bad)
        listener.add_notify_handler(got.append)
        run(self.sender, "notify chan, 'eight'")
        support.wait_readable(listener.fileno())
        with self.assertLogs("stuntgres", logging.ERROR) as logs:
            self.assertEqual(self.take(timeout=0), [])
        self.assertEqual(got, [Notify("chan", "eight", self.pid)])
        self.assertEqual(list(listener._notify_backlog), [])
        self.assertEqual(len(logs.records), 1)
        self.assertRegex(
            logs.records[0].getMessage(),
            r"^notify handler <function .*bad at 0x[0-9a-f]+> failed: boom$",
        )
        listener.remove_notify_handler(bad)
        run(self.sender, "notify chan, 'nine'")
        support.wait_readable(listener.fileno())
        self.assertEqual(run(listener, "select 1"), [(b"1",)])
        self.assertEqual([n.payload for n in got], ["eight", "nine"])
        listener.remove_notify_handler(got.append)
        with self.assertRaises(ValueError):
            listener.remove_notify_handler(bad)
        run(self.sender, "notify chan, 'ten'")
        self.assertEqual(
            [n.payload for n in self.take(timeout=10, stop_after=1)], ["ten"]
        )

    def test_unlisten(self) -> None:
        run(self.listener, "unlisten chan")
        run(self.sender, "notify chan, 'gone'")
        self.assertEqual(self.take(timeout=0.2), [])

    def test_other_channel_and_several_listeners(self) -> None:
        second = self.connect(autocommit=True)
        run(second, "listen chan")
        run(second, "listen other")
        run(self.sender, "notify other, 'x'; notify chan, 'y'")
        self.assertEqual(
            [(n.channel, n.payload) for n in second.notifies(timeout=10, stop_after=2)],
            [("other", "x"), ("chan", "y")],
        )
        self.assertEqual(
            [(n.channel, n.payload) for n in self.take(timeout=10, stop_after=1)],
            [("chan", "y")],
        )

    def test_close_while_another_thread_listens(self) -> None:
        listener = self.listener
        outcome: list[Any] = []

        def listen() -> None:
            try:
                outcome.append(list(listener.notifies()))
            except e.OperationalError as exc:
                outcome.append(str(exc))

        thread = threading.Thread(target=listen)
        thread.start()
        self.addCleanup(thread.join)
        # No synchronisation is needed: wherever the thread is, it must end
        # with this error within one wait of notifies().
        started = time.monotonic()
        listener.close()
        thread.join(10)
        self.assertLess(time.monotonic() - started, 5.0)
        self.assertEqual(outcome, ["the connection is closed"])

    def test_closed_connection(self) -> None:
        self.listener.close()
        with self.assertRaises(e.OperationalError) as caught:
            self.take(timeout=0)
        self.assertEqual(str(caught.exception), "the connection is closed")
        self.assertIs(self.listener.lock.locked(), False)
