from __future__ import annotations

from stuntgres import errors
from stuntgres.pq import ConnStatus, ExecStatus, PGconn, PGresult, ext
from tests import support


class ExtGateTest(support.LibraryTestCase):
    """Check that real libpq rejects optional native extensions."""

    @support.only_modes("oracle", "server")
    def test_absent_with_libpq(self) -> None:
        """Missing extension symbols raise the supported-library diagnostic."""
        with self.assertRaises(errors.NotSupportedError) as caught:
            ext.version()
        self.assertEqual(
            str(caught.exception),
            "PQXversion is not available in the loaded library",
        )
        with self.assertRaises(errors.NotSupportedError):
            ext.cluster_drop(b"x")


class ExtTest(support.DatabaseTestCase):
    """Exercise native controls using independently specified outcomes."""

    modes = ("native",)

    def setUp(self) -> None:
        """Connect to this test's isolated fixture and arrange release."""
        super().setUp()
        self.conn = PGconn.connect(self.conninfo.encode())
        self.addCleanup(self.conn.finish)
        self.assertEqual(self.conn.status, ConnStatus.OK)

    def _exec(self, sql: bytes, status: ExecStatus) -> PGresult:
        result = self.conn.exec_(sql)
        self.assertIsNotNone(result)
        assert result is not None
        self.addCleanup(result.clear)
        self.assertEqual(result.status, status)
        return result

    def _create_table(self) -> None:
        self._exec(b"create table et (a int4)", ExecStatus.COMMAND_OK)
        self._exec(b"insert into et values (1)", ExecStatus.COMMAND_OK)

    def _rows(self, sql: bytes) -> list[tuple[bytes | None, ...]]:
        result = self._exec(sql, ExecStatus.TUPLES_OK)
        return result.get_rows(0, 9)

    def test_version(self) -> None:
        """Expose the independently specified native library version."""
        self.assertEqual(ext.version(), b"0.1.0")

    def test_reset(self) -> None:
        """Reset removes persistent tables but keeps the connection usable."""
        self._create_table()
        self.assertIsNone(ext.reset(self.conn))
        self.assertEqual(
            self._rows(b"select count(*) from pg_class where relname = 'et'"),
            [(b"0",)],
        )
        self.assertEqual(self._rows(b"select 1"), [(b"1",)])

    def test_dump_restore(self) -> None:
        """Owned dump bytes and bytearray restores replace database contents."""
        self._create_table()
        data = ext.dump(self.conn)
        self.assertIsInstance(data, bytes)
        self.assertTrue(data)
        self.assertIsNone(ext.reset(self.conn))
        self.assertIsNone(ext.restore(self.conn, data))
        self.assertEqual(self._rows(b"select a from et"), [(b"1",)])
        self.assertIsNone(ext.restore(self.conn, bytearray(data)))
        self.assertEqual(self._rows(b"select a from et"), [(b"1",)])

    def test_reset_inside_transaction_fails(self) -> None:
        """Reset rejects an explicit transaction with its exact diagnostic."""
        self._exec(b"begin", ExecStatus.COMMAND_OK)
        try:
            with self.assertRaises(errors.OperationalError) as caught:
                ext.reset(self.conn)
            self.assertEqual(
                str(caught.exception),
                "reset failed: cannot reset or restore the database inside a "
                "transaction block",
            )
        finally:
            self._exec(b"rollback", ExecStatus.COMMAND_OK)

    def test_cluster_drop(self) -> None:
        """Dropping an isolated cluster requires all its connections closed."""
        self.assertIsNone(ext.cluster_drop(b"never-used-host", b"5432"))
        host = support.conninfo_dict(self.conninfo)["host"].encode()
        with self.assertRaises(errors.OperationalError) as caught:
            ext.cluster_drop(host, b"5432")
        message = str(caught.exception)
        self.assertTrue(message.startswith("cluster_drop failed: cluster "))
        self.assertTrue(message.endswith("open connections"))
        self.conn.finish()
        self.assertIsNone(ext.cluster_drop(host, b"5432"))

    def test_closed(self) -> None:
        """Every connection control reports the exact closed-connection error."""
        self.conn.finish()
        for control, args in (
            (ext.reset, (self.conn,)),
            (ext.dump, (self.conn,)),
            (ext.restore, (self.conn, b"")),
        ):
            with self.subTest(control=control.__name__):
                with self.assertRaises(errors.OperationalError) as caught:
                    control(*args)
                self.assertEqual(str(caught.exception), "the connection is closed")
