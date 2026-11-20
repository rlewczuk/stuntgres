"""Lifecycle and real-cluster witnesses for the native test backend."""
from __future__ import annotations

import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

from stuntgres import pq
from stuntgres.pq import _ffi
from tests import support
from tests.support import native
from tests.support.raw import RawConn


class NativeBackendUnitTest(unittest.TestCase):
    """Check startup, allocation and no-op shutdown without loading libspq."""

    def setUp(self) -> None:
        """Give each test a real temporary repository and scoped environment."""
        super().setUp()
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.path = self.root / "build" / "libspq" / "lib" / "libspq.so"
        environment = mock.patch.dict(os.environ, {"STUNTGRES_LIBSPQ": "sentinel"})
        environment.start()
        self.addCleanup(environment.stop)
        ffi = mock.patch.object(
            _ffi, "get", side_effect=AssertionError("unexpected native library load")
        )
        self.ffi_get = ffi.start()
        self.addCleanup(ffi.stop)
        self.backend = native.Backend(str(self.root / "unused"), str(self.root))

    def test_missing_library_and_stop(self) -> None:
        """Missing startup preserves the environment; stop is always harmless."""
        for _ in range(2):
            self.assertIsNone(self.backend.stop())
        with self.assertRaises(RuntimeError) as caught:
            self.backend.start()
        self.assertEqual(
            str(caught.exception),
            f"{self.path} not found: run 'make libspq' first",
        )
        for _ in range(2):
            self.assertIsNone(self.backend.stop())
        self.assertEqual(os.environ["STUNTGRES_LIBSPQ"], "sentinel")
        self.ffi_get.assert_not_called()

    def test_present_library_and_stop(self) -> None:
        """An empty real file suffices; repeated stop leaves its path published."""
        self.path.parent.mkdir(parents=True)
        self.path.touch()
        self.assertIsNone(self.backend.start())
        self.assertEqual(os.environ["STUNTGRES_LIBSPQ"], str(self.path))
        for _ in range(2):
            self.assertIsNone(self.backend.stop())
        self.assertEqual(os.environ["STUNTGRES_LIBSPQ"], str(self.path))
        self.ffi_get.assert_not_called()

    def test_counter_survives_instances_and_lifecycle(self) -> None:
        """Allocation stays unique across instances, starts and stops."""
        self.path.parent.mkdir(parents=True)
        self.path.touch()
        conninfos = [self.backend.acquire(), self.backend.acquire()]
        other = native.Backend(str(self.root / "other"), str(self.root))
        conninfos.append(other.acquire())
        self.backend.start()
        conninfos.append(self.backend.acquire())
        self.backend.stop()
        conninfos.append(self.backend.acquire())
        self.backend.start()
        conninfos.append(self.backend.acquire())
        other.start()
        conninfos.append(other.acquire())
        other.stop()
        conninfos.append(other.acquire())
        for conninfo in conninfos:
            self.assertRegex(conninfo, r"^host=t\d{5} port=5432 dbname=test user=test$")
        self.assertEqual(len(set(conninfos)), len(conninfos))
        self.ffi_get.assert_not_called()


class NativeBackendTest(support.DatabaseTestCase):
    """Prove native identity, isolated clusters and actual cluster destruction."""

    modes = ("native",)

    def setUp(self) -> None:
        """Close the fixture connection before its registered cluster release."""
        super().setUp()
        self.conn = RawConn(self.conninfo)
        self.addCleanup(self.conn.close)

    def test_conninfo(self) -> None:
        """Use the prescribed opaque cluster identity and fixed session fields."""
        self.assertRegex(self.conninfo, r"^host=t\d{5} port=5432 dbname=test user=test$")

    def test_library(self) -> None:
        """Expose the real native flavor, drop symbol and library version."""
        self.assertEqual(_ffi.get().flavor, "libspq")
        self.assertTrue(pq.has_function("SPQXclusterDrop"))
        self.assertEqual(pq.version(), 180006)

    def test_fresh_cluster_per_test_a(self) -> None:
        """Start without isolated, then create it in this fixture only."""
        self.assertEqual(
            self.conn.execute(
                "select count(*) from pg_class where relname = 'isolated'"
            ),
            [(b"0",)],
        )
        self.assertEqual(self.conn.execute("create table isolated (a int4)"), [])

    def test_fresh_cluster_per_test_b(self) -> None:
        """Independently start without isolated, then create it here."""
        self.assertEqual(
            self.conn.execute(
                "select count(*) from pg_class where relname = 'isolated'"
            ),
            [(b"0",)],
        )
        self.assertEqual(self.conn.execute("create table isolated (a int4)"), [])

    def test_session_facts(self) -> None:
        """Report the specified default database, role and engine version."""
        self.assertEqual(
            self.conn.execute("select current_database(), current_user"),
            [(b"test", b"test")],
        )
        self.assertEqual(self.conn.execute("show server_version_num"), [(b"180000",)])

    def test_release_drops_the_cluster(self) -> None:
        """Reconnect to the same released identity and find a fresh catalog."""
        extra = support.backend.acquire()
        self.addCleanup(support.backend.release, extra)
        conn = RawConn(extra)
        self.addCleanup(conn.close)
        self.assertEqual(conn.execute("create table isolated (a int4)"), [])
        conn.close()
        support.backend.release(extra)
        recreated = RawConn(extra)
        self.addCleanup(recreated.close)
        self.assertEqual(
            recreated.execute(
                "select count(*) from pg_class where relname = 'isolated'"
            ),
            [(b"0",)],
        )

    def test_release_with_an_open_connection_fails(self) -> None:
        """Refuse a live cluster, then allow release after its connection closes."""
        extra = support.backend.acquire()
        self.addCleanup(support.backend.release, extra)
        conn = RawConn(extra)
        self.addCleanup(conn.close)
        with self.assertRaises(RuntimeError) as caught:
            support.backend.release(extra)
        self.assertTrue(str(caught.exception).startswith("cluster "))
        self.assertIn("not dropped", str(caught.exception))
        conn.close()
        self.assertIsNone(support.backend.release(extra))
