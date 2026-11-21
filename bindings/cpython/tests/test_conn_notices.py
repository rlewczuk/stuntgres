"""Tests of the notice handlers of a connection."""
from __future__ import annotations

import logging
from typing import Any

from stuntgres._diagnostic import Diagnostic
from tests.dbapi_util import ConnTestCase, run

NOISY = """create function noisy(n int) returns int language plpgsql as $$
begin
  raise notice 'hello %', n;
  raise warning 'careful' using detail = 'a detail', hint = 'a hint',
    errcode = '01234';
  raise info 'za\u017c\u00f3\u0142\u0107';
  return n + 1;
end $$"""
CONTEXT = "PL/pgSQL function noisy(integer) line %d at RAISE"
TEXT = "za\u017c\u00f3\u0142\u0107"


def fields(diag: Diagnostic) -> tuple[Any, ...]:
    return (
        diag.severity, diag.sqlstate, diag.message_primary, diag.message_detail,
        diag.message_hint, diag.context,
    )


class NoticesTest(ConnTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.conn = self.connect(autocommit=True)
        self.seen: list[Any] = []

    def collect(self, diag: Diagnostic) -> None:
        self.seen.append(fields(diag))

    def test_notices_of_a_function(self) -> None:
        conn = self.conn
        run(conn, NOISY)
        conn.add_notice_handler(self.collect)
        self.assertEqual(run(conn, "select noisy(1)"), [(b"2",)])
        self.assertEqual(
            self.seen,
            [
                ("NOTICE", "00000", "hello 1", None, None, CONTEXT % 3),
                ("WARNING", "01234", "careful", "a detail", "a hint", CONTEXT % 4),
                ("INFO", "00000", TEXT, None, None, CONTEXT % 6),
            ],
        )

    def test_the_handler_gets_a_diagnostic(self) -> None:
        got: list[Any] = []
        self.conn.add_notice_handler(got.append)
        run(self.conn, "drop table if exists nosuch_table")
        self.assertEqual(len(got), 1)
        diag = got[0]
        self.assertIs(type(diag), Diagnostic)
        self.assertEqual(diag.severity, "NOTICE")
        self.assertEqual(diag.severity_nonlocalized, "NOTICE")
        self.assertEqual(diag.sqlstate, "00000")
        self.assertEqual(
            diag.message_primary, 'table "nosuch_table" does not exist, skipping'
        )
        self.assertIsNone(diag.message_detail)
        self.assertIsNone(diag.table_name)

    def test_warning_of_the_server(self) -> None:
        self.conn.add_notice_handler(self.collect)
        run(self.conn, "commit")
        self.assertEqual(
            self.seen,
            [("WARNING", "25P01", "there is no transaction in progress", None, None,
              None)],
        )

    def test_several_handlers_and_removal(self) -> None:
        conn = self.conn
        first: list[Any] = []
        second: list[Any] = []

        def one(diag: Diagnostic) -> None:
            first.append(diag.message_primary)

        def two(diag: Diagnostic) -> None:
            second.append(diag.message_primary)

        conn.add_notice_handler(one)
        conn.add_notice_handler(two)
        run(conn, "do $$ begin raise notice 'a'; end $$")
        conn.remove_notice_handler(one)
        run(conn, "do $$ begin raise notice 'b'; end $$")
        conn.remove_notice_handler(two)
        run(conn, "do $$ begin raise notice 'c'; end $$")
        self.assertEqual(first, ["a"])
        self.assertEqual(second, ["a", "b"])
        with self.assertRaises(ValueError):
            conn.remove_notice_handler(one)

    def test_a_raising_handler_is_logged(self) -> None:
        conn = self.conn

        def bad(diag: Diagnostic) -> None:
            raise ValueError("boom")

        conn.add_notice_handler(bad)
        conn.add_notice_handler(self.collect)
        with self.assertLogs("stuntgres", logging.ERROR) as logs:
            rows = run(conn, "do $$ begin raise notice 'a'; end $$; select 5")
        self.assertEqual(rows, [(b"5",)])
        self.assertEqual(len(logs.records), 1)
        record = logs.records[0]
        self.assertEqual(record.levelno, logging.ERROR)
        self.assertRegex(
            record.getMessage(), r"^notice handler <function .*bad at 0x[0-9a-f]+>"
            r" failed: boom$",
        )
        self.assertIsNotNone(record.exc_info)
        self.assertEqual([item[2] for item in self.seen], ["a"])

    def test_client_min_messages(self) -> None:
        conn = self.conn
        run(conn, NOISY)
        conn.add_notice_handler(self.collect)
        run(conn, "set client_min_messages to warning")
        run(conn, "select noisy(2)")
        self.assertEqual([item[0] for item in self.seen], ["WARNING", "INFO"])

    def test_text_is_decoded_with_the_client_encoding(self) -> None:
        conn = self.conn
        run(conn, "set client_encoding to latin2")
        conn.add_notice_handler(self.collect)
        run(conn, "do $$ begin raise notice 'za\u017c\u00f3\u0142\u0107'; end $$")
        self.assertEqual(
            [item[2] for item in self.seen],
            ["za\u017c\u00f3\u0142\u0107"],
        )

    def test_no_handler_no_output(self) -> None:
        self.assertEqual(self.conn._notice_handlers, ())
        self.assertEqual(run(self.conn, "do $$ begin raise notice 'a'; end $$"), [])

    def test_handlers_belong_to_one_connection(self) -> None:
        other = self.connect(autocommit=True)
        self.conn.add_notice_handler(self.collect)
        run(other, "do $$ begin raise notice 'other'; end $$")
        self.assertEqual(self.seen, [])
