from __future__ import annotations

from stuntgres import errors
from stuntgres.pq import ConnStatus, Escaping, PGconn
from tests import support


class EscapingTest(support.DatabaseTestCase):
    """Check literal escaping contracts without executing statements."""

    def connect(self) -> PGconn:
        """Connect to the isolated fixture and register immediate cleanup."""
        conn = PGconn.connect(self.conninfo.encode())
        self.addCleanup(conn.finish)
        self.assertEqual(conn.status, ConnStatus.OK)
        return conn

    def test_literal(self) -> None:
        """Include quotes and preserve the leading escape-literal space."""
        esc = Escaping(self.connect())
        self.assertEqual(esc.escape_literal(b"it's"), b"'it''s'")
        self.assertEqual(esc.escape_literal(b"a\\b"), b" E'a\\\\b'")
        self.assertEqual(esc.escape_literal(b""), b"''")
        self.assertEqual(esc.escape_literal(bytearray(b"x")), b"'x'")

    def test_identifier(self) -> None:
        """Quote identifiers and double embedded double quotes."""
        esc = Escaping(self.connect())
        self.assertEqual(esc.escape_identifier(b'a"b'), b'"a""b"')
        self.assertEqual(esc.escape_identifier(b"Tab le"), b'"Tab le"')
        self.assertEqual(esc.escape_identifier(b""), b'""')

    def test_string(self) -> None:
        """Escape string contents without adding surrounding quotes."""
        esc = Escaping(self.connect())
        self.assertEqual(esc.escape_string(b"it's"), b"it''s")
        self.assertEqual(esc.escape_string(b"a\\b"), b"a\\b")
        self.assertEqual(esc.escape_string(b""), b"")

    def test_bytea(self) -> None:
        """Use hexadecimal bytea output without a trailing terminator."""
        esc = Escaping(self.connect())
        self.assertEqual(esc.escape_bytea(b"\x00\x01a'\\"), b"\\x000161275c")
        self.assertEqual(esc.escape_bytea(b""), b"\\x")

    def test_unescape(self) -> None:
        """Decode both bytea formats while preserving embedded NUL bytes."""
        esc = Escaping(self.connect())
        self.assertEqual(esc.unescape_bytea(b"\\x000161"), b"\x00\x01a")
        self.assertEqual(esc.unescape_bytea(b"\\000\\001a"), b"\x00\x01a")
        self.assertEqual(esc.unescape_bytea(b"abc"), b"abc")
        self.assertEqual(esc.unescape_bytea(b""), b"")

    def test_invalid_encoding(self) -> None:
        """Report complete method-specific diagnostics for invalid UTF8."""
        esc = Escaping(self.connect())
        with self.assertRaises(errors.OperationalError) as caught:
            esc.escape_literal(b"\xff\xfe")
        self.assertEqual(
            str(caught.exception),
            "escape_literal failed: invalid multibyte character",
        )
        with self.assertRaises(errors.OperationalError) as caught:
            esc.escape_identifier(b"\xff")
        self.assertEqual(
            str(caught.exception),
            "escape_identifier failed: invalid multibyte character",
        )
        with self.assertRaises(errors.OperationalError) as caught:
            esc.escape_string(b"\xff'")
        self.assertEqual(
            str(caught.exception),
            "escape_string failed: invalid multibyte character",
        )

    def test_without_connection(self) -> None:
        """Establish global defaults before exercising connectionless calls."""
        self.connect()
        noc = Escaping()
        self.assertEqual(noc.escape_string(b"it's"), b"it''s")
        self.assertEqual(noc.escape_string(b"a\\b"), b"a\\b")
        self.assertEqual(noc.escape_bytea(b"\x00\x01a'\\"), b"\\000\\001a''\\\\")
        self.assertEqual(noc.unescape_bytea(b"\\x6162"), b"ab")
        with self.assertRaises(errors.OperationalError) as caught:
            noc.escape_literal(b"x")
        self.assertEqual(
            str(caught.exception), "escape_literal failed: no connection provided"
        )
        with self.assertRaises(errors.OperationalError) as caught:
            noc.escape_identifier(b"x")
        self.assertEqual(
            str(caught.exception), "escape_identifier failed: no connection provided"
        )

    def test_standard_conforming_strings_off(self) -> None:
        """Honor string settings supplied only through connection options."""
        conn = PGconn.connect(
            self.conninfo.encode() + b" options='-c standard_conforming_strings=off'"
        )
        self.addCleanup(conn.finish)
        self.assertEqual(conn.status, ConnStatus.OK)
        self.assertEqual(conn.parameter_status(b"standard_conforming_strings"), b"off")
        esc = Escaping(conn)
        self.assertEqual(esc.escape_string(b"a\\b"), b"a\\\\b")
        self.assertEqual(esc.escape_bytea(b"\x00"), b"\\\\x00")
        self.assertEqual(esc.escape_literal(b"a\\b"), b" E'a\\\\b'")

    def test_closed_connection(self) -> None:
        """Reject literal escaping after the connection has been finished."""
        conn = self.connect()
        conn.finish()
        esc = Escaping(conn)
        with self.assertRaises(errors.OperationalError) as caught:
            esc.escape_literal(b"x")
        self.assertEqual(str(caught.exception), "the connection is closed")
