"""Tests of ConnectionInfo."""
from __future__ import annotations

from stuntgres import errors as e
from stuntgres import pq
from stuntgres._connection_info import ConnectionInfo
from stuntgres.conninfo import conninfo_to_dict
from tests import support


class ConnectionInfoTest(support.DatabaseTestCase):
    def setUp(self) -> None:
        super().setUp()
        extra = " options='-c geqo=off' application_name='my app'"
        self.pgconn = pq.PGconn.connect((self.conninfo + extra).encode())
        self.addCleanup(self.pgconn.finish)
        self.assertEqual(self.pgconn.status, 0, self.pgconn.error_message)
        self.info = ConnectionInfo(self.pgconn)
        self.given = support.conninfo_dict(self.conninfo)

    def run_sql(self, sql: str) -> int:
        return self.pgconn.exec_(sql.encode()).status

    def test_where_the_connection_leads(self) -> None:
        info, given = self.info, self.given
        self.assertEqual(info.host, given["host"])
        self.assertEqual(info.port, int(given["port"]))
        self.assertEqual(info.dbname, given["dbname"])
        self.assertEqual(info.user, given["user"])
        self.assertEqual(info.password, given.get("password", ""))
        self.assertEqual(info.options, "-c geqo=off")
        self.assertEqual(ConnectionInfo.__module__, "stuntgres")

    def test_parameters_and_dsn(self) -> None:
        params = self.info.get_parameters()
        for keyword in ("host", "dbname", "user"):
            self.assertEqual(params[keyword], self.given[keyword], keyword)
        port = next(
            option for option in pq.Conninfo.get_defaults()
            if option.keyword == b"port"
        )
        # Defaults are omitted; a mapped nondefault fixture port must be retained.
        if self.given["port"].encode() == port.compiled:
            self.assertNotIn("port", params)
        else:
            self.assertEqual(params["port"], self.given["port"])
        self.assertEqual(params["options"], "-c geqo=off")
        self.assertEqual(params["application_name"], "my app")
        self.assertNotIn("password", params)
        dsn = self.info.dsn
        self.assertNotIn("password", dsn)
        self.assertIn("application_name='my app'", dsn)
        self.assertIn("options='-c geqo=off'", dsn)
        self.assertEqual(conninfo_to_dict(dsn), params)

    def test_session_facts(self) -> None:
        info = self.info
        self.assertIs(info.status, pq.ConnStatus.OK)
        self.assertIs(info.transaction_status, pq.TransactionStatus.IDLE)
        self.assertEqual(self.run_sql("begin"), pq.ExecStatus.COMMAND_OK)
        self.assertIs(info.transaction_status, pq.TransactionStatus.INTRANS)
        self.assertEqual(info.parameter_status("server_encoding"), "UTF8")
        self.assertEqual(info.parameter_status("client_encoding"), "UTF8")
        self.assertEqual(info.parameter_status("application_name"), "my app")
        self.assertEqual(info.parameter_status("standard_conforming_strings"), "on")
        self.assertEqual(info.parameter_status("integer_datetimes"), "on")
        self.assertEqual(info.parameter_status("DateStyle"), "ISO, MDY")
        self.assertEqual(info.parameter_status("IntervalStyle"), "postgres")
        self.assertIsNone(info.parameter_status("nosuch"))
        self.assertGreaterEqual(info.server_version, 180000)
        self.assertLess(info.server_version, 190000)
        self.assertGreater(info.backend_pid, 0)

    def test_encoding(self) -> None:
        info = self.info
        self.assertEqual(info.encoding, "utf-8")
        self.assertEqual(self.run_sql("set client_encoding to latin1"), 1)
        self.assertEqual(info.encoding, "iso8859-1")
        self.assertEqual(info.parameter_status("client_encoding"), "LATIN1")
        self.assertEqual(self.run_sql("set client_encoding to sql_ascii"), 1)
        self.assertEqual(info.encoding, "ascii")
        self.assertEqual(self.run_sql("set client_encoding to 'EUC_TW'"), 1)
        with self.assertRaises(e.NotSupportedError) as caught:
            info.encoding
        self.assertEqual(
            str(caught.exception), "client encoding EUC_TW has no Python codec"
        )

    def test_error_message(self) -> None:
        self.assertEqual(self.info.error_message, "")
        self.assertEqual(self.run_sql("select 1/0"), pq.ExecStatus.FATAL_ERROR)
        self.assertEqual(self.info.error_message, "ERROR:  division by zero")

    def test_after_finish(self) -> None:
        self.pgconn.finish()
        info = self.info
        self.assertIs(info.status, pq.ConnStatus.BAD)
        self.assertIs(info.transaction_status, pq.TransactionStatus.UNKNOWN)
        self.assertEqual(info.error_message, "")
        self.assertEqual(info.encoding, "utf-8")
        for name in ("host", "port", "dbname", "server_version", "backend_pid", "dsn"):
            with self.assertRaises(e.OperationalError) as caught:
                getattr(info, name)
            self.assertEqual(str(caught.exception), "the connection is closed", name)
        with self.assertRaises(e.OperationalError):
            info.parameter_status("server_encoding")
