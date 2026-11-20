"""Literal PostgreSQL oracle facts, isolation and cleanup-failure witnesses."""
from __future__ import annotations

import os
import tempfile
from unittest import mock

from tests import support
from tests.support import libpq
from tests.support.raw import RawConn


class OracleBackendTest(support.DatabaseTestCase):
    """Exercise the real pinned container and its database-per-test contract."""

    modes = ("oracle",)

    def test_conninfo(self) -> None:
        """Return the prescribed TCP conninfo for an isolated test database."""
        self.assertRegex(
            self.conninfo,
            r"^host=127\.0\.0\.1 port=\d+ dbname=t\d{5} "
            r"user=stuntgres password=stuntgres sslmode=disable$",
        )

    def test_server_facts(self) -> None:
        """Observe literal PostgreSQL 18.6 version, locale and capacity facts."""
        raw = RawConn(self.conninfo)
        self.addCleanup(raw.close)
        self.assertEqual(raw.execute("show server_version_num"), [(b"180006",)])
        self.assertEqual(raw.execute("show server_encoding"), [(b"UTF8",)])
        self.assertEqual(
            raw.execute("show max_prepared_transactions"), [(b"100",)]
        )
        self.assertEqual(
            raw.execute(
                "select datcollate, datctype from pg_database "
                "where datname = current_database()"
            ),
            [(b"C", b"C")],
        )
        rows = raw.execute("select current_database()")
        self.assertEqual(len(rows), 1)
        self.assertEqual(len(rows[0]), 1)
        name = rows[0][0]
        self.assertIsNotNone(name)
        assert name is not None
        self.assertRegex(name.decode("ascii"), r"^t\d{5}$")

    def test_release_drops_the_database(self) -> None:
        """Reject a fresh connection after release drops a populated database."""
        extra = support.backend.acquire()
        try:
            raw = RawConn(extra)
            self.addCleanup(raw.close)
            try:
                raw.execute("create table release_witness (value integer)")
            finally:
                raw.close()
        finally:
            support.backend.release(extra)
        with self.assertRaisesRegex(RuntimeError, r"does not exist$"):
            unexpected = RawConn(extra)
            self.addCleanup(unexpected.close)

    def test_release_with_an_open_connection(self) -> None:
        """Force-drop a database while its real connection remains open."""
        extra = support.backend.acquire()
        try:
            raw = RawConn(extra)
            self.addCleanup(raw.close)
        finally:
            support.backend.release(extra)

    def test_container_label(self) -> None:
        """Find exactly the runner's prescribed name through its PID label."""
        self.assertEqual(
            libpq.run(
                "docker", "ps", "--filter",
                "label=stuntgres.cpython.pid=" + str(os.getpid()),
                "--format", "{{.Names}}",
            ),
            "stuntgres-cpython-" + str(os.getpid()),
        )

    def test_stop_without_docker_preserves_execution_failure(self) -> None:
        """Detach and close a real admin even when Docker cannot be launched."""
        from tests.support.oracle import Backend

        backend = Backend("", "")
        backend.name = support.unique_name("stuntgres-cpython-unstarted")
        self.addCleanup(backend.stop)
        raw = RawConn(self.conninfo)
        self.addCleanup(raw.close)
        backend._admin = raw
        original = RuntimeError("oracle consumer failure without docker")
        saved_path = os.environ.get("PATH")
        with tempfile.TemporaryDirectory() as empty_path:
            try:
                os.environ["PATH"] = empty_path
                with self.assertRaises(RuntimeError) as caught:
                    try:
                        raise original
                    finally:
                        backend.stop()
                backend.stop()
                self.assertIs(caught.exception, original)
                self.assertEqual(
                    str(caught.exception), "oracle consumer failure without docker"
                )
                self.assertIsNone(backend._admin)
                self.assertIsNone(raw._ptr)
            finally:
                if saved_path is None:
                    os.environ.pop("PATH", None)
                else:
                    os.environ["PATH"] = saved_path

    def test_stop_removes_container_after_admin_close_failure(self) -> None:
        """Remove a real extra container despite a failing real admin close."""
        from tests.support.oracle import Backend

        backend = Backend("", "")
        backend.name = support.unique_name("stuntgres-cpython-close-failure")
        self.addCleanup(backend.stop)
        backend.start()
        admin = backend._admin
        self.assertIsNotNone(admin)
        assert admin is not None
        self.addCleanup(admin.close)
        close = admin.close

        def failing_close() -> None:
            """Close the real connection before injecting its cleanup failure."""
            close()
            raise RuntimeError("oracle injected admin close failure")

        original = RuntimeError("oracle consumer failure before admin close")
        with mock.patch.object(admin, "close", failing_close):
            with self.assertRaises(RuntimeError) as caught:
                try:
                    raise original
                finally:
                    backend.stop()
        self.assertIs(caught.exception, original)
        self.assertEqual(
            str(caught.exception), "oracle consumer failure before admin close"
        )
        self.assertIsNone(backend._admin)
        self.assertIsNone(admin._ptr)
        self.assertEqual(
            libpq.run(
                "docker", "ps", "-a", "--filter", f"name=^/{backend.name}$",
                "--format", "{{.Names}}",
            ),
            "",
        )
        backend.stop()
