from __future__ import annotations

import select
import time

from stuntgres import errors
from stuntgres.pq import DiagnosticField, ExecStatus, PGconn, PGresult
from tests import support


class RowModesTest(support.DatabaseTestCase):
    """Check row modes against literal PostgreSQL result streams."""

    def setUp(self) -> None:
        """Connect to this test's isolated database and register cleanup."""
        super().setUp()
        self.conn = PGconn.connect(self.conninfo.encode())
        self.addCleanup(self.conn.finish)
        self.conn.nonblocking = 1

    def _exchange(self) -> list[PGresult]:
        deadline = time.monotonic() + 10.0
        fd = self.conn.socket
        pending = self.conn.flush()
        while pending == 1:
            remaining = deadline - time.monotonic()
            self.assertGreater(remaining, 0, "rowmode exchange timed out flushing")
            readable, writable, _ = select.select([fd], [fd], [], remaining)
            self.assertTrue(readable or writable, "rowmode exchange timed out")
            if readable:
                self.conn.consume_input()
            pending = self.conn.flush()
        results: list[PGresult] = []
        while True:
            self.assertGreater(
                deadline - time.monotonic(), 0, "rowmode exchange timed out draining"
            )
            self.conn.consume_input()
            while self.conn.is_busy():
                remaining = deadline - time.monotonic()
                self.assertGreater(remaining, 0, "rowmode exchange timed out reading")
                support.wait_readable(fd, remaining)
                self.conn.consume_input()
            result = self.conn.get_result()
            if result is None:
                return results
            self.addCleanup(result.clear)
            results.append(result)

    def _observations(
        self, results: list[PGresult]
    ) -> list[tuple[str, int, list[tuple[bytes | None, ...]], bytes]]:
        return [
            (ExecStatus(r.status).name, r.ntuples, r.get_rows(0, 9), r.command_status)
            for r in results
        ]

    def test_single_row(self) -> None:
        """Return each row separately followed by the command completion."""
        self.conn.send_query(b"select g from generate_series(1, 3) g")
        self.conn.set_single_row_mode()
        self.assertEqual(self._observations(self._exchange()), [
            ("SINGLE_TUPLE", 1, [(b"1",)], b""),
            ("SINGLE_TUPLE", 1, [(b"2",)], b""),
            ("SINGLE_TUPLE", 1, [(b"3",)], b""),
            ("TUPLES_OK", 0, [], b"SELECT 3"),
        ])

    def test_single_row_no_rows(self) -> None:
        """Retain field metadata in an empty single-row result."""
        self.conn.send_query(b"select 1 where false")
        self.conn.set_single_row_mode()
        results = self._exchange()
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].status, ExecStatus.TUPLES_OK)
        self.assertEqual(results[0].ntuples, 0)
        self.assertEqual(results[0].nfields, 1)

    def test_single_row_then_error(self) -> None:
        """Drain through the fatal result after already delivered rows."""
        self.conn.send_query(b"select g from generate_series(1, 2) g; select 1/0")
        self.conn.set_single_row_mode()
        results = self._exchange()
        self.assertEqual([ExecStatus(r.status).name for r in results], [
            "SINGLE_TUPLE", "SINGLE_TUPLE", "TUPLES_OK", "FATAL_ERROR",
        ])
        self.assertEqual(results[-1].error_field(DiagnosticField.SQLSTATE), b"22012")

    def test_single_row_when_idle(self) -> None:
        """Reject single-row mode without an outstanding query."""
        with self.assertRaises(errors.OperationalError) as caught:
            self.conn.set_single_row_mode()
        self.assertEqual(str(caught.exception), "set_single_row_mode failed")

    @support.requires_function("PQsetChunkedRowsMode")
    def test_chunked_partial_last(self) -> None:
        """Preserve the partial chunk's tag and empty terminal tag."""
        self.conn.send_query(b"select g from generate_series(1, 5) g")
        self.conn.set_chunked_rows_mode(2)
        self.assertEqual(self._observations(self._exchange()), [
            ("TUPLES_CHUNK", 2, [(b"1",), (b"2",)], b""),
            ("TUPLES_CHUNK", 2, [(b"3",), (b"4",)], b""),
            ("TUPLES_CHUNK", 1, [(b"5",)], b"SELECT 5"),
            ("TUPLES_OK", 0, [], b""),
        ])

    @support.requires_function("PQsetChunkedRowsMode")
    def test_chunked_exact(self) -> None:
        """Place the tag on completion when all chunks are full."""
        self.conn.send_query(b"select g from generate_series(1, 4) g")
        self.conn.set_chunked_rows_mode(2)
        self.assertEqual(self._observations(self._exchange()), [
            ("TUPLES_CHUNK", 2, [(b"1",), (b"2",)], b""),
            ("TUPLES_CHUNK", 2, [(b"3",), (b"4",)], b""),
            ("TUPLES_OK", 0, [], b"SELECT 4"),
        ])

    @support.requires_function("PQsetChunkedRowsMode")
    def test_chunked_when_idle(self) -> None:
        """Reject chunked mode without an outstanding query."""
        with self.assertRaises(errors.OperationalError) as caught:
            self.conn.set_chunked_rows_mode(2)
        self.assertEqual(str(caught.exception), "set_chunked_rows_mode failed")

    def test_closed(self) -> None:
        """Reject both modes after finishing the connection."""
        self.conn.finish()
        with self.assertRaises(errors.OperationalError) as single:
            self.conn.set_single_row_mode()
        self.assertEqual(str(single.exception), "the connection is closed")
        with self.assertRaises(errors.OperationalError) as chunked:
            self.conn.set_chunked_rows_mode(2)
        self.assertEqual(str(chunked.exception), "the connection is closed")
