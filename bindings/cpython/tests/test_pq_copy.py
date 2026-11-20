from __future__ import annotations

import time

from stuntgres import errors
from stuntgres.pq import DiagnosticField, ExecStatus, PGconn, PGresult
from tests import support


class CopyTest(support.DatabaseTestCase):
    """Check COPY transfers and diagnostics against independent literal outcomes."""

    def setUp(self) -> None:
        """Create an isolated connection and the two-row COPY fixture."""
        super().setUp()
        self.conn = PGconn.connect(self.conninfo.encode())
        self.addCleanup(self.conn.finish)
        for sql in (b"create table ct(a int4, b text)",
                    b"insert into ct values (1, 'x'), (2, null)"):
            self.assertEqual(self._result(self.conn.exec_(sql)).status,
                             ExecStatus.COMMAND_OK)

    def _result(self, result: PGresult | None) -> PGresult:
        self.assertIsNotNone(result)
        assert result is not None
        self.addCleanup(result.clear)
        return result

    def _error(self, result: PGresult, state: bytes, message: bytes) -> None:
        self.assertEqual(result.status, ExecStatus.FATAL_ERROR)
        self.assertEqual(result.error_field(DiagnosticField.SQLSTATE), state)
        self.assertEqual(result.error_field(DiagnosticField.MESSAGE_PRIMARY), message)

    def test_copy_out(self) -> None:
        """Read text rows and NULL, then collect the final COPY command tag."""
        result = self._result(self.conn.exec_(b"copy ct to stdout"))
        self.assertEqual(result.status, ExecStatus.COPY_OUT)
        self.assertEqual(result.nfields, 2)
        self.assertEqual(result.binary_tuples, 0)
        for expected in ((4, b"1\tx\n"), (5, b"2\t\\N\n"), (-1, b"")):
            count, view = self.conn.get_copy_data(0)
            self.assertIsInstance(view, memoryview)
            self.assertEqual((count, bytes(view)), expected)
        result = self._result(self.conn.get_result())
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        self.assertEqual(result.command_status, b"COPY 2")
        self.assertIsNone(self.conn.get_result())

    def test_copy_in(self) -> None:
        """Accept all three buffer forms and report the imported row count."""
        result = self._result(self.conn.exec_(b"copy ct from stdin"))
        self.assertEqual(result.status, ExecStatus.COPY_IN)
        self.assertEqual(result.nfields, 2)
        for buffer in (b"3\ty\n", bytearray(b"4\t\\N\n"), memoryview(b"5\tz\n")):
            self.assertEqual(self.conn.put_copy_data(buffer), 1)
        self.assertEqual(self.conn.put_copy_end(), 1)
        result = self._result(self.conn.get_result())
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        self.assertEqual(result.command_status, b"COPY 3")
        self.assertEqual(result.command_tuples, 3)
        self.assertIsNone(self.conn.get_result())
        result = self._result(self.conn.exec_(b"select count(*) from ct"))
        self.assertEqual(result.get_value(0, 0), b"5")

    def test_copy_in_aborted(self) -> None:
        """Abort COPY with an exact diagnostic and preserve statement atomicity."""
        self._result(self.conn.exec_(b"copy ct from stdin"))
        self.conn.put_copy_data(b"6\tw\n")
        self.assertEqual(self.conn.put_copy_end(b"stop here"), 1)
        self._error(self._result(self.conn.get_result()), b"57014",
                    b"COPY from stdin failed: stop here")
        self.assertIsNone(self.conn.get_result())
        result = self._result(self.conn.exec_(b"select count(*) from ct"))
        self.assertEqual(result.get_value(0, 0), b"2")

    def test_copy_in_bad_data(self) -> None:
        """Report the exact input-conversion error and COPY location."""
        self._result(self.conn.exec_(b"copy ct from stdin"))
        self.conn.put_copy_data(b"bad line without tab\n")
        self.conn.put_copy_end()
        result = self._result(self.conn.get_result())
        self._error(result, b"22P02",
                    b'invalid input syntax for type integer: "bad line without tab"')
        self.assertEqual(result.error_field(DiagnosticField.CONTEXT),
                         b'COPY ct, line 1, column a: "bad line without tab"')

    def test_async_copy_out(self) -> None:
        """Poll COPY rows with one deadline, tolerating buffered data and wakeups."""
        self.conn.send_query(b"copy (select g from generate_series(1, 3) g) to stdout")
        result = self._result(self.conn.get_result())
        self.assertEqual(result.status, ExecStatus.COPY_OUT)
        rows: list[tuple[int, bytes]] = []
        deadline = time.monotonic() + 10.0
        while True:
            remaining = deadline - time.monotonic()
            self.assertGreater(remaining, 0.0, "COPY polling deadline expired")
            count, view = self.conn.get_copy_data(1)
            self.assertIsInstance(view, memoryview)
            if count == 0:
                self.assertEqual(bytes(view), b"")
                support.wait_readable(self.conn.socket, remaining)
                self.conn.consume_input()
                continue
            rows.append((count, bytes(view)))
            if count == -1:
                break
        self.assertEqual(rows, [(2, b"1\n"), (2, b"2\n"), (2, b"3\n"), (-1, b"")])
        result = self._result(self.conn.get_result())
        self.assertEqual(result.status, ExecStatus.COMMAND_OK)
        self.assertEqual(result.command_status, b"COPY 3")

    def test_outside_copy(self) -> None:
        """Reset error text before each idle COPY operation and check it exactly."""
        for name, args, message in (
            ("put_copy_data", (b"x",), "put_copy_data failed: no COPY in progress"),
            ("put_copy_end", (), "put_copy_end failed: no COPY in progress"),
            ("get_copy_data", (0,), "get_copy_data failed: no COPY in progress"),
        ):
            with self.subTest(method=name):
                result = self._result(self.conn.exec_(b"select 1"))
                self.assertEqual(result.status, ExecStatus.TUPLES_OK)
                result.clear()
                with self.assertRaises(errors.OperationalError) as caught:
                    getattr(self.conn, name)(*args)
                self.assertEqual(str(caught.exception), message)

    def test_closed(self) -> None:
        """Reject all COPY operations after closing the connection."""
        self.conn.finish()
        for name, args in (("put_copy_data", (b"x",)), ("put_copy_end", ()),
                           ("get_copy_data", (0,))):
            with self.subTest(method=name):
                with self.assertRaises(errors.OperationalError) as caught:
                    getattr(self.conn, name)(*args)
                self.assertEqual(str(caught.exception), "the connection is closed")
