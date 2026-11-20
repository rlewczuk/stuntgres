"""Independent witnesses for the test-support fixtures and helpers."""
from __future__ import annotations

import asyncio
from collections.abc import Generator
import inspect
import socket
import unittest
from unittest import mock

from tests import support
from tests.support.raw import RawConn


class SupportUnitTest(unittest.TestCase):
    """Exercise support helpers without a database or native library."""

    def test_wait_readable(self) -> None:
        """Wait only for readability and report the complete timeout message."""
        a, b = socket.socketpair()
        with a, b:
            fd = a.fileno()
            self.assertIs(support.is_readable(fd, 0.01), False)
            with self.assertRaises(AssertionError) as caught:
                support.wait_readable(fd, 0.01)
            self.assertEqual(
                str(caught.exception),
                f"descriptor {fd} not readable within 0.01 s",
            )
            b.send(b"x")
            self.assertIs(support.is_readable(fd, 10.0), True)
            self.assertIsNone(support.wait_readable(fd))

    def test_unique_name(self) -> None:
        """Names are distinct and retain the requested prefix."""
        self.assertNotEqual(support.unique_name(), support.unique_name())
        self.assertRegex(support.unique_name("r"), r"^r_\d+_\d+$")

    def test_run_gen(self) -> None:
        """Drive read readiness and close a generator when its deadline expires."""
        def body() -> Generator[int, int, tuple[str, int]]:
            value = 0
            while not value:
                value = yield 1
            return ("done", value)

        a, b = socket.socketpair()
        with a, b:
            b.send(b"x")
            self.assertEqual(support.run_gen(body(), a.fileno()), ("done", 1))

        a, b = socket.socketpair()
        with a, b:
            gen = body()
            with self.assertRaises(AssertionError) as caught:
                support.run_gen(gen, a.fileno(), timeout=0.01)
            self.assertEqual(
                str(caught.exception), "generator not finished within its time limit"
            )
            self.assertIsNone(gen.gi_frame)

    def test_run_gen_conn(self) -> None:
        """Connection-style generators receive the write-ready mask."""
        a, b = socket.socketpair()
        with a, b:
            def body() -> Generator[tuple[int, int], int, int]:
                return (yield (a.fileno(), 2))

            self.assertEqual(support.run_gen_conn(body()), 2)

    def test_only_modes(self) -> None:
        """Mode gates skip lazily and preserve an allowed return value."""
        @support.only_modes("oracle")
        def body(case: unittest.TestCase) -> str:
            return "ran"

        with mock.patch.object(support, "mode", "unit"):
            with self.assertRaises(unittest.SkipTest) as caught:
                body(self)
            self.assertEqual(str(caught.exception), "runs only in mode oracle")
        with mock.patch.object(support, "mode", "oracle"):
            self.assertEqual(body(self), "ran")

    def test_gates_keep_coroutine_functions(self) -> None:
        """Both gates preserve async identity without loading native features."""
        @support.only_modes("oracle")
        async def body(case: unittest.TestCase) -> str:
            return "ran"

        @support.requires_function("PQexec")
        async def feature_body(case: unittest.TestCase) -> str:
            return "ran"

        self.assertTrue(inspect.iscoroutinefunction(body))
        self.assertTrue(inspect.iscoroutinefunction(feature_body))
        with mock.patch.object(support, "mode", "oracle"):
            self.assertEqual(asyncio.run(body(self)), "ran")
        with mock.patch.object(support, "mode", "unit"):
            with self.assertRaises(unittest.SkipTest) as caught:
                asyncio.run(body(self))
            self.assertEqual(str(caught.exception), "runs only in mode oracle")

    def test_conninfo_dict(self) -> None:
        """Parse the backend's unquoted keyword connection string."""
        self.assertEqual(
            support.conninfo_dict("host=127.0.0.1 port=5 dbname=t00001 user=u"),
            {"host": "127.0.0.1", "port": "5", "dbname": "t00001", "user": "u"},
        )

    def test_case_markers(self) -> None:
        """Expose the exact runner markers on each fixture base."""
        self.assertEqual(support.LibraryTestCase.needs, "library")
        self.assertEqual(support.DatabaseTestCase.needs, "database")
        self.assertEqual(support.AsyncDatabaseTestCase.needs, "database")


class SupportDatabaseTest(support.DatabaseTestCase):
    """Exercise isolated database fixtures and bare blocking connections."""

    def setUp(self) -> None:
        """Acquire the fixture before opening and registering its connection."""
        super().setUp()
        self.conn = RawConn(self.conninfo)
        self.addCleanup(self.conn.close)

    def test_isolated_a(self) -> None:
        """Start with no table and create an empty table in this fixture."""
        self.assertEqual(
            self.conn.execute(
                "select count(*) from pg_class where relname = 'isolated'"
            ),
            [(b"0",)],
        )
        self.assertEqual(self.conn.execute("create table isolated (a int4)"), [])
        self.assertEqual(self.conn.execute("select count(*) from isolated"), [(b"0",)])

    def test_isolated_b(self) -> None:
        """Independently start with no table and create an empty table."""
        self.assertEqual(
            self.conn.execute(
                "select count(*) from pg_class where relname = 'isolated'"
            ),
            [(b"0",)],
        )
        self.assertEqual(self.conn.execute("create table isolated (a int4)"), [])
        self.assertEqual(self.conn.execute("select count(*) from isolated"), [(b"0",)])

    def test_raw_rows(self) -> None:
        """Preserve the distinction between bytes, SQL NULL, and empty bytes."""
        self.assertEqual(
            self.conn.execute("select 1, null::text, ''"), [(b"1", None, b"")]
        )

    def test_raw_error(self) -> None:
        """Surface the reference missing-relation diagnostic prefix."""
        with self.assertRaises(RuntimeError) as caught:
            self.conn.execute("select 1 from nosuch")
        self.assertTrue(
            str(caught.exception).startswith('ERROR:  relation "nosuch" does not exist'),
            str(caught.exception),
        )

    @support.only_modes("oracle", "server")
    def test_raw_cannot_connect(self) -> None:
        """Surface the reference refused-connection diagnostic prefix."""
        with self.assertRaises(RuntimeError) as caught:
            RawConn("host=127.0.0.1 port=1 sslmode=disable")
        self.assertTrue(
            str(caught.exception).startswith(
                'cannot connect: connection to server at "127.0.0.1", port 1 failed: '
                "Connection refused"
            ),
            str(caught.exception),
        )


class SupportAsyncDatabaseTest(support.AsyncDatabaseTestCase):
    """Exercise async fixture acquisition and coroutine-aware mode gates."""

    async def test_database(self) -> None:
        """Use the acquired database from an asynchronous test body."""
        conn = RawConn(self.conninfo)
        self.addCleanup(conn.close)
        self.assertEqual(conn.execute("select 1"), [(b"1",)])

    @support.only_modes("oracle", "server", "native")
    async def test_gated_coroutine_runs(self) -> None:
        """Await an allowed coroutine before checking its database result."""
        await asyncio.sleep(0)
        conn = RawConn(self.conninfo)
        self.addCleanup(conn.close)
        self.assertEqual(conn.execute("select 2"), [(b"2",)])

    @support.only_modes("nosuchmode")
    async def test_gated_coroutine_skips(self) -> None:
        """Never execute the body excluded by its impossible mode."""
        self.fail("must be skipped")
