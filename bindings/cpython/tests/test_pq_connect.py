from __future__ import annotations

import gc
import select
import time
import weakref
from unittest import mock

from stuntgres import errors
from stuntgres.pq import ConnStatus, PGconn, Ping, PollingStatus, TransactionStatus
from tests import support


def _finish_reference(ref: weakref.ReferenceType[PGconn]) -> None:
    conn = ref()
    if conn is not None:
        conn.finish()


class ConnectTest(support.DatabaseTestCase):
    """Exercise public connection ownership and independently specified status."""

    def connect(self) -> PGconn:
        """Connect to the isolated fixture and always arrange explicit release."""
        conn = PGconn.connect(self.conninfo.encode())
        self.addCleanup(conn.finish)
        self.assertEqual(conn.status, ConnStatus.OK)
        return conn

    def _poll(self, conn: PGconn) -> list[int]:
        deadline = time.monotonic() + 10.0
        seen: list[int] = []
        while True:
            self.assertLess(time.monotonic(), deadline, "connection polling timed out")
            state = conn.connect_poll()
            seen.append(state)
            if state in (PollingStatus.OK, PollingStatus.FAILED):
                return seen
            remaining = deadline - time.monotonic()
            self.assertGreater(remaining, 0.0, "connection polling timed out")
            if state == PollingStatus.READING:
                support.wait_readable(conn.socket, remaining)
            elif state == PollingStatus.WRITING:
                writable = select.select([], [conn.socket], [], remaining)[1]
                self.assertTrue(writable, "connection descriptor not writable")
            else:
                self.fail(f"unexpected connection polling state: {state}")

    def test_connected(self) -> None:
        """Expose fixture identity and literal PostgreSQL session facts."""
        conn = self.connect()
        want = support.conninfo_dict(self.conninfo)
        self.assertEqual(conn.status, 0)
        self.assertEqual(conn.transaction_status, 0)
        self.assertEqual(conn.error_message, b"")
        self.assertEqual(conn.db, want["dbname"].encode())
        self.assertEqual(conn.user, want["user"].encode())
        self.assertEqual(conn.host, want["host"].encode())
        self.assertEqual(conn.port, want["port"].encode())
        self.assertEqual(conn.password, want.get("password", "").encode())
        self.assertEqual(conn.options, b"")
        self.assertEqual(conn.protocol_version, 3)
        self.assertEqual(conn.server_version // 10000, 18)
        self.assertGreater(conn.backend_pid, 0)
        self.assertGreaterEqual(conn.socket, 0)
        self.assertIsInstance(conn.pgconn_ptr, int)

    def test_parameter_status(self) -> None:
        """Return exact session parameters and reject non-byte parameter names."""
        conn = self.connect()
        parameters = {
            b"client_encoding": b"UTF8",
            b"server_encoding": b"UTF8",
            b"integer_datetimes": b"on",
            b"standard_conforming_strings": b"on",
            b"DateStyle": b"ISO, MDY",
            b"IntervalStyle": b"postgres",
            b"is_superuser": b"on",
        }
        for name, value in parameters.items():
            with self.subTest(name=name):
                self.assertEqual(conn.parameter_status(name), value)
        self.assertIsNone(conn.parameter_status(b"nosuch"))
        with self.assertRaises(TypeError) as caught:
            conn.parameter_status("x")
        self.assertEqual(str(caught.exception), "bytes expected, got str")

    def test_encoding(self) -> None:
        """Translate supported session codecs and diagnose unsupported EUC_TW."""
        self.assertEqual(self.connect()._encoding, "utf-8")
        latin = PGconn.connect(self.conninfo.encode() + b" client_encoding=LATIN1")
        self.addCleanup(latin.finish)
        self.assertEqual(latin.status, ConnStatus.OK)
        self.assertEqual(latin.parameter_status(b"client_encoding"), b"LATIN1")
        self.assertEqual(latin._encoding, "iso8859-1")
        unsupported = PGconn.connect(
            self.conninfo.encode() + b" client_encoding=EUC_TW"
        )
        self.addCleanup(unsupported.finish)
        self.assertEqual(unsupported.status, ConnStatus.OK)
        with self.assertRaises(errors.NotSupportedError) as caught:
            _ = unsupported._encoding
        self.assertEqual(
            str(caught.exception), "client encoding EUC_TW has no Python codec"
        )

    def test_info(self) -> None:
        """Copy every fixture connection option into independently owned values."""
        conn = self.connect()
        got = {option.keyword: option.val for option in conn.info}
        for key, value in support.conninfo_dict(self.conninfo).items():
            with self.subTest(key=key):
                self.assertEqual(got[key.encode()], value.encode())

    def test_finish(self) -> None:
        """Release idempotently and distinguish closed access from lost sockets."""
        conn = self.connect()
        conn.finish()
        conn.finish()
        self.assertEqual(conn.status, ConnStatus.BAD)
        self.assertEqual(conn.transaction_status, TransactionStatus.UNKNOWN)
        self.assertEqual(conn.error_message, b"")
        self.assertIsNone(conn.pgconn_ptr)
        for name in ("db", "socket", "backend_pid", "server_version", "info"):
            with self.subTest(member=name):
                with self.assertRaises(errors.OperationalError) as caught:
                    getattr(conn, name)
                self.assertEqual(str(caught.exception), "the connection is closed")
        for name in ("connect_poll", "reset", "parameter_status"):
            with self.subTest(member=name):
                with self.assertRaises(errors.OperationalError) as caught:
                    if name == "parameter_status":
                        conn.parameter_status(b"x")
                    else:
                        getattr(conn, name)()
                self.assertEqual(str(caught.exception), "the connection is closed")

    def test_bad_conninfo(self) -> None:
        """Keep malformed attempts owned and expose the exact parse diagnostic."""
        conn = PGconn.connect(b"nonsense")
        self.addCleanup(conn.finish)
        self.assertEqual(conn.status, 1)
        self.assertEqual(
            conn.error_message,
            b'missing "=" after "nonsense" in connection info string\n',
        )
        self.assertEqual(
            conn.get_error_message(),
            'missing "=" after "nonsense" in connection info string',
        )
        with self.assertRaises(errors.OperationalError) as caught:
            _ = conn.socket
        self.assertEqual(str(caught.exception), "the connection is lost")
        conn.finish()

    def test_connect_type(self) -> None:
        """Reject text connection strings at the bytes-only public boundary."""
        with self.assertRaises(TypeError):
            PGconn.connect("dbname=x")

    @support.only_modes("oracle", "server")
    def test_refused(self) -> None:
        """Preserve the exact libpq connection-refused diagnostic."""
        conn = PGconn.connect(
            b"host=127.0.0.1 port=1 dbname=x user=y "
            b"connect_timeout=2 sslmode=disable"
        )
        self.addCleanup(conn.finish)
        self.assertEqual(conn.status, 1)
        self.assertEqual(
            conn.error_message,
            b'connection to server at "127.0.0.1", port 1 failed: '
            b"Connection refused\n\tIs the server running on that host and "
            b"accepting TCP/IP connections?\n",
        )

    @support.only_modes("oracle", "server")
    def test_no_such_database(self) -> None:
        """Report the independently specified missing-database fatal message."""
        conn = PGconn.connect(self.conninfo.encode() + b" dbname=nosuchdb")
        self.addCleanup(conn.finish)
        self.assertEqual(conn.status, 1)
        self.assertTrue(
            conn.error_message.endswith(
                b'failed: FATAL:  database "nosuchdb" does not exist\n'
            ),
            conn.error_message,
        )

    @support.only_modes("oracle", "server")
    def test_wrong_password(self) -> None:
        """Report the independently specified password-authentication failure."""
        conn = PGconn.connect(self.conninfo.encode() + b" password=wrong")
        self.addCleanup(conn.finish)
        self.assertEqual(conn.status, 1)
        self.assertTrue(
            conn.error_message.endswith(
                b'failed: FATAL:  password authentication failed for user '
                b'"stuntgres"\n'
            ),
            conn.error_message,
        )

    def test_ping(self) -> None:
        """Distinguish a reachable fixture from malformed connection options."""
        self.assertEqual(PGconn.ping(self.conninfo.encode()), Ping.OK)
        self.assertEqual(PGconn.ping(b"nonsense"), Ping.NO_ATTEMPT)

    @support.only_modes("oracle", "server")
    def test_ping_no_response(self) -> None:
        """Classify a bounded refused network probe as no response."""
        self.assertEqual(
            PGconn.ping(b"host=127.0.0.1 port=1 connect_timeout=2"),
            Ping.NO_RESPONSE,
        )

    def test_connect_start(self) -> None:
        """Complete a nonblocking attempt using bounded descriptor readiness."""
        conn = PGconn.connect_start(self.conninfo.encode())
        self.addCleanup(conn.finish)
        seen = self._poll(conn)
        self.assertEqual(seen[-1], PollingStatus.OK)
        self.assertEqual(conn.status, 0)

    @support.only_modes("oracle", "server")
    def test_connect_start_states(self) -> None:
        """Observe the exact network polling states without constraining native."""
        conn = PGconn.connect_start(self.conninfo.encode())
        self.addCleanup(conn.finish)
        seen = self._poll(conn)
        self.assertEqual(seen[0], PollingStatus.WRITING)
        self.assertEqual(
            set(seen),
            {PollingStatus.WRITING, PollingStatus.READING, PollingStatus.OK},
        )
        self.assertEqual(seen[-1], PollingStatus.OK)
        self.assertEqual(conn.status, 0)

    def test_reset(self) -> None:
        """Replace the backend session while retaining a usable connection."""
        conn = self.connect()
        pid = conn.backend_pid
        conn.reset()
        self.assertEqual(conn.status, 0)
        self.assertNotEqual(conn.backend_pid, pid)

    def test_finalizer(self) -> None:
        """Collect a live connection without retaining it through cleanup."""
        conn = PGconn.connect(self.conninfo.encode())
        ref = weakref.ref(conn)
        self.addCleanup(_finish_reference, ref)
        self.assertEqual(conn.status, ConnStatus.OK)
        del conn
        gc.collect()
        self.assertIsNone(ref())

    def test_finalizer_in_another_process(self) -> None:
        """Suppress inherited-pointer finalization without an unsafe real fork."""
        conn = self.connect()
        ptr = conn.pgconn_ptr
        with mock.patch("os.getpid", return_value=conn._lib.pid + 1):
            conn.__del__()
            self.assertEqual(conn.pgconn_ptr, ptr)
        conn.finish()
        self.assertIsNone(conn.pgconn_ptr)

    def test_mro(self) -> None:
        """Compose the six mixins in their exact order without instance dicts."""
        self.assertEqual(
            [cls.__name__ for cls in PGconn.__mro__],
            [
                "PGconn",
                "PreparedMixin",
                "RowModesMixin",
                "CancelMixin",
                "NotifyMixin",
                "CopyMixin",
                "ExecMixin",
                "PGconnBase",
                "object",
            ],
        )
        self.assertEqual(PGconn.__slots__, ())
        self.assertFalse(hasattr(self.connect(), "__dict__"))

    def test_not_defined(self) -> None:
        """Omit deliberately unsupported libpq connection interfaces."""
        for name in (
            "needs_password",
            "used_password",
            "ssl_in_use",
            "used_gssapi",
            "hostaddr",
            "tty",
            "full_protocol_version",
            "pipeline_status",
            "cancel_conn",
            "trace",
            "reset_start",
            "encrypt_password",
            "make_empty_result",
        ):
            with self.subTest(name=name):
                self.assertFalse(hasattr(PGconn, name))
