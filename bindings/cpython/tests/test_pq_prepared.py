from __future__ import annotations

import select
import time
import unittest
from types import SimpleNamespace

from stuntgres import errors
from stuntgres.pq import DiagnosticField, ExecStatus, PGconn, PGresult
from stuntgres.pq._ffi import _missing
from tests import support


class PreparedTest(support.DatabaseTestCase):
    """Check prepared statements and portals against literal PostgreSQL results."""

    def setUp(self) -> None:
        """Connect to this test's isolated fixture database."""
        super().setUp()
        self.conn = PGconn.connect(self.conninfo.encode())
        self.addCleanup(self.conn.finish)

    def _result(self, result: PGresult | None) -> PGresult:
        self.assertIsNotNone(result)
        assert result is not None
        self.addCleanup(result.clear)
        return result

    def _error(self, result: PGresult, state: bytes, message: bytes) -> None:
        self.assertEqual(result.status, ExecStatus.FATAL_ERROR)
        self.assertEqual(result.error_field(DiagnosticField.SQLSTATE), state)
        self.assertEqual(result.error_field(DiagnosticField.MESSAGE_PRIMARY), message)

    def _begin(self) -> None:
        self._result(self.conn.exec_(b"begin"))
        self.addCleanup(self._rollback)

    def _rollback(self) -> None:
        self.conn.nonblocking = 0
        self.conn.exec_(b"rollback").clear()

    def _exchange(self) -> PGresult:
        deadline = time.monotonic() + 10.0
        fd = self.conn.socket
        pending = self.conn.flush()
        while pending:
            remaining = deadline - time.monotonic()
            self.assertGreater(remaining, 0, "prepared exchange timed out flushing")
            readable, writable, _ = select.select([fd], [fd], [], remaining)
            self.assertTrue(readable or writable, "prepared exchange timed out")
            if readable:
                self.conn.consume_input()
            pending = self.conn.flush()
        results = []
        while True:
            self.assertGreater(deadline - time.monotonic(), 0,
                               "prepared exchange timed out draining")
            self.conn.consume_input()
            while self.conn.is_busy():
                remaining = deadline - time.monotonic()
                self.assertGreater(remaining, 0, "prepared exchange timed out reading")
                support.wait_readable(fd, remaining)
                self.conn.consume_input()
            result = self.conn.get_result()
            if result is None:
                break
            results.append(self._result(result))
        self.assertEqual(len(results), 1)
        return results[0]

    def test_prepare_and_execute(self) -> None:
        """Preserve text NULLs and explicit binary parameter/result formats."""
        result = self._result(self.conn.prepare(
            b"st1", b"select $1::int4 + $2::int4 as s, $3::text as t"
        ))
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        self.assertEqual(result.command_status, b"")
        self.assertEqual(result.ntuples, 0)
        result = self._result(self.conn.exec_prepared(b"st1", [b"1", b"2", None]))
        self.assertEqual(result.get_rows(0, 9), [(b"3", None)])
        result = self._result(self.conn.exec_prepared(
            b"st1", [b"\x00\x00\x00\x05", b"\x00\x00\x00\x06", b"t"], [1, 1, 0], 1
        ))
        self.assertEqual(result.binary_tuples, 1)
        self.assertEqual(result.get_rows(0, 9), [(b"\x00\x00\x00\x0b", b"t")])

    def test_describe_prepared(self) -> None:
        """Report inferred parameter types and result columns without rows."""
        self._result(self.conn.prepare(
            b"st1", b"select $1::int4 + $2::int4 as s, $3::text as t"
        ))
        result = self._result(self.conn.describe_prepared(b"st1"))
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        self.assertEqual(result.nparams, 3)
        self.assertEqual([result.param_type(i) for i in range(3)], [23, 23, 25])
        self.assertEqual(result.param_type(3), 0)
        self.assertEqual(result.nfields, 2)
        self.assertEqual([result.fname(i) for i in range(2)], [b"s", b"t"])
        self.assertEqual([result.ftype(i) for i in range(2)], [23, 25])
        self.assertEqual(result.ntuples, 0)

    def test_prepare_with_types(self) -> None:
        """Use explicit parameter OIDs for otherwise untyped placeholders."""
        self._result(self.conn.prepare(b"st2", b"select $1, $2", [23, 25]))
        result = self._result(self.conn.describe_prepared(b"st2"))
        self.assertEqual(result.nparams, 2)
        self.assertEqual([result.param_type(i) for i in range(2)], [23, 25])
        self.assertEqual([result.ftype(i) for i in range(2)], [23, 25])

    def test_describe_non_select(self) -> None:
        """Describe insertion parameters without inventing result columns."""
        self._result(self.conn.exec_(b"create table pt (id int4)"))
        self._result(self.conn.prepare(b"st3", b"insert into pt (id) values ($1)"))
        result = self._result(self.conn.describe_prepared(b"st3"))
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        self.assertEqual(result.nparams, 1)
        self.assertEqual(result.nfields, 0)

    def test_unnamed(self) -> None:
        """Prepare and execute the unnamed statement."""
        result = self._result(self.conn.prepare(b"", b"select $1::int4 as u"))
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        result = self._result(self.conn.exec_prepared(b"", [b"9"]))
        self.assertEqual(result.get_rows(0, 9), [(b"9",)])

    def test_errors_are_results(self) -> None:
        """Keep missing and duplicate statement errors in owned PGresults."""
        for result in (
            self._result(self.conn.exec_prepared(b"nosuch", [])),
            self._result(self.conn.describe_prepared(b"nosuch")),
        ):
            self._error(result, b"26000", b'prepared statement "nosuch" does not exist')
        self._result(self.conn.prepare(b"st1", b"select 1"))
        result = self._result(self.conn.prepare(b"st1", b"select 1"))
        self._error(result, b"42P05", b'prepared statement "st1" already exists')

    def test_describe_portal(self) -> None:
        """Describe a SQL cursor without consuming or closing it."""
        self._begin()
        result = self._result(self.conn.exec_(
            b"declare cur1 cursor for select 1 as one, 'x'::text as two"
        ))
        self.assertEqual(result.command_status, b"DECLARE CURSOR")
        result = self._result(self.conn.describe_portal(b"cur1"))
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        self.assertEqual(result.nfields, 2)
        self.assertEqual([result.fname(i) for i in range(2)], [b"one", b"two"])
        self.assertEqual([result.ftype(i) for i in range(2)], [23, 25])
        self.assertEqual(result.nparams, 0)
        self.assertEqual(self.conn.transaction_status, 2)
        result = self._result(self.conn.exec_(b"fetch all from cur1"))
        self.assertEqual(result.get_rows(0, 9), [(b"1", b"x")])

    def test_describe_portal_unknown(self) -> None:
        """Return the exact error for an absent portal in a transaction."""
        self._begin()
        result = self._result(self.conn.describe_portal(b"nosuch"))
        self._error(result, b"34000", b'portal "nosuch" does not exist')

    @support.requires_function("PQclosePortal")
    def test_close_portal(self) -> None:
        """Close a cursor portal so its next fetch fails."""
        self._begin()
        self._result(self.conn.exec_(b"declare cur1 cursor for select 1"))
        result = self._result(self.conn.close_portal(b"cur1"))
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        self.assertEqual(result.command_status, b"")
        result = self._result(self.conn.exec_(b"fetch 1 from cur1"))
        self._error(result, b"34000", b'cursor "cur1" does not exist')

    @support.requires_function("PQclosePrepared")
    def test_close_prepared(self) -> None:
        """Close a statement and accept closing an already absent statement."""
        self._result(self.conn.prepare(b"st2", b"select $1, $2", [23, 25]))
        result = self._result(self.conn.close_prepared(b"st2"))
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        self.assertEqual(result.command_status, b"")
        result = self._result(self.conn.exec_prepared(b"st2", [b"1", b"2"]))
        self._error(result, b"26000", b'prepared statement "st2" does not exist')
        result = self._result(self.conn.close_prepared(b"nosuch"))
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)

    def test_send_variants(self) -> None:
        """Drain every nonblocking prepare, execute and describe exchange."""
        self.conn.nonblocking = 1
        self.assertIsNone(self.conn.send_prepare(b"sp1", b"select $1::int4 as v"))
        self.assertEqual(self._exchange().status, ExecStatus.COMMAND_OK)
        self.assertIsNone(self.conn.send_query_prepared(b"sp1", [b"3"]))
        self.assertEqual(self._exchange().get_rows(0, 9), [(b"3",)])
        self.assertIsNone(self.conn.send_describe_prepared(b"sp1"))
        result = self._exchange()
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        self.assertEqual(result.nparams, 1)
        self.assertEqual(result.nfields, 1)
        self._begin()
        self._result(self.conn.exec_(b"declare cur2 cursor for select 1 as one"))
        self.assertIsNone(self.conn.send_describe_portal(b"cur2"))
        self.assertEqual(self._exchange().fname(0), b"one")

    @support.requires_function("PQsendClosePrepared")
    def test_send_close_variants(self) -> None:
        """Drain both asynchronous closes, requiring the companion portal API."""
        self._begin()
        self._result(self.conn.exec_(b"declare cur2 cursor for select 1"))
        self._result(self.conn.prepare(b"sp1", b"select 1"))
        self.conn.nonblocking = 1
        self.assertIsNone(self.conn.send_close_portal(b"cur2"))
        self.assertEqual(self._exchange().status, ExecStatus.COMMAND_OK)
        self.assertIsNone(self.conn.send_close_prepared(b"sp1"))
        self.assertEqual(self._exchange().status, ExecStatus.COMMAND_OK)

    def test_type_errors(self) -> None:
        """Reject text names and mismatched local parameter format counts."""
        with self.assertRaises(TypeError) as caught:
            self.conn.prepare("x", b"select 1")
        self.assertEqual(str(caught.exception), "bytes expected, got str")
        with self.assertRaises(ValueError) as caught:
            self.conn.exec_prepared(b"st1", [b"1"], [0, 0])
        self.assertEqual(str(caught.exception),
                         "got 1 param_values but 2 param_formats")


class OptionalCloseOrderTest(unittest.TestCase):
    """Exercise real missing-symbol stubs without loading a native library."""

    def setUp(self) -> None:
        """Build an inert connection with only local optional-call stubs."""
        self.methods = {
            "close_prepared": "PQclosePrepared",
            "send_close_prepared": "PQsendClosePrepared",
            "close_portal": "PQclosePortal",
            "send_close_portal": "PQsendClosePortal",
        }
        self.conn = object.__new__(PGconn)
        self.conn._ptr = None
        self.conn._lib = SimpleNamespace(**{
            symbol: _missing(symbol) for symbol in self.methods.values()
        })
        self.addCleanup(setattr, self.conn, "_ptr", None)

    def test_closed_connection_precedes_validation(self) -> None:
        """A closed pointer wins over invalid names and unavailable functions."""
        for method in self.methods:
            for name in ("x", b"x"):
                with self.subTest(method=method, name=name):
                    with self.assertRaises(errors.OperationalError) as caught:
                        getattr(self.conn, method)(name)
                    self.assertEqual(str(caught.exception), "the connection is closed")

    def test_name_validation_precedes_missing_symbol(self) -> None:
        """An open inert pointer rejects str before invoking the missing stub."""
        self.conn._ptr = 1
        for method in self.methods:
            with self.subTest(method=method):
                with self.assertRaises(TypeError) as caught:
                    getattr(self.conn, method)("x")
                self.assertEqual(str(caught.exception), "bytes expected, got str")

    def test_valid_name_reaches_missing_symbol(self) -> None:
        """Valid bytes expose each actual optional-function stub's exact error."""
        self.conn._ptr = 1
        for method, symbol in self.methods.items():
            with self.subTest(method=method):
                with self.assertRaises(errors.NotSupportedError) as caught:
                    getattr(self.conn, method)(b"x")
                self.assertEqual(str(caught.exception),
                                 f"{symbol} is not available in the loaded library")
