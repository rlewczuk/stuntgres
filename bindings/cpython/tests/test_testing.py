"""Tests of stuntgres.testing.temp_cluster."""
from __future__ import annotations

import logging
import re

import stuntgres
from stuntgres import errors as e
from stuntgres import testing
from stuntgres.conninfo import conninfo_to_dict
from tests import support
from tests.dbapi_util import run

HOST = re.compile(r"^temp-[0-9a-f]{32}$")


class TempClusterWithoutLibspqTest(support.LibraryTestCase):
    modes = ("oracle", "server")

    def test_exports(self) -> None:
        self.assertEqual(testing.__all__, ["temp_cluster"])

    def test_conninfo_then_refusal(self) -> None:
        seen: list[str] = []
        with self.assertRaises(e.NotSupportedError) as caught:
            with testing.temp_cluster() as conninfo:
                seen.append(conninfo)
        self.assertEqual(
            str(caught.exception),
            "PQXclusterDrop is not available in the loaded library",
        )
        options = conninfo_to_dict(seen[0])
        self.assertRegex(options.pop("host"), HOST)
        self.assertEqual(options, {"dbname": "test", "user": "test"})

    def test_the_error_of_the_block_wins(self) -> None:
        with self.assertLogs("stuntgres", logging.WARNING) as logs:
            with self.assertRaises(ValueError) as caught:
                with testing.temp_cluster(dbname="app", user="alice") as conninfo:
                    raise ValueError(conninfo)
        options = conninfo_to_dict(str(caught.exception))
        host = options.pop("host")
        self.assertEqual(options, {"dbname": "app", "user": "alice"})
        self.assertEqual(
            [record.getMessage() for record in logs.records],
            [f"cluster {host} was not dropped: PQXclusterDrop is not available in the"
             " loaded library"],
        )


class TempClusterTest(support.LibraryTestCase):
    """Against libspq: expectations from docs/LIBSPQ.md sections 5.1 and 6."""

    modes = ("native",)

    def test_fresh_cluster_each_time(self) -> None:
        hosts = []
        for _ in range(2):
            with testing.temp_cluster() as conninfo:
                host = conninfo_to_dict(conninfo)["host"]
                self.addCleanup(stuntgres.drop_cluster, host)
                hosts.append(host)
                conn = stuntgres.connect(conninfo, autocommit=True)
                self.addCleanup(conn.close)
                try:
                    count = "select count(*) from pg_class where relname = 'kept'"
                    self.assertEqual(run(conn, count), [(b"0",)])
                    run(conn, "create table kept (a int4)")
                    self.assertEqual(
                        run(conn, "select current_database(), current_user"),
                        [(b"test", b"test")],
                    )
                finally:
                    conn.close()
        self.assertNotEqual(hosts[0], hosts[1])
        for host in hosts:
            self.assertRegex(host, HOST)

    def test_an_open_connection_fails_the_drop(self) -> None:
        with self.assertRaises(e.OperationalError) as caught:
            with testing.temp_cluster() as conninfo:
                host = conninfo_to_dict(conninfo)["host"]
                self.addCleanup(stuntgres.drop_cluster, host)
                conn = stuntgres.connect(conninfo)
                self.addCleanup(conn.close)
        self.assertTrue(str(caught.exception).startswith("cluster_drop failed: "))