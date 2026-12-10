from __future__ import annotations

from typing import Any
from unittest import mock

from stuntgres.pq import ConnStatus, DiagnosticField, ExecStatus, PGconn, PGresult
from stuntgres.pq import _rows
from tests import support


_SELECT = (
    b"select id, name, amount, note, flag, big, data, 1+1 as expr "
    b"from rt order by id"
)
_ROWS = [
    (b"1", b"one", b"1.50", None, b"t", b"10000000000", b"\\x00ff", b"2"),
    (b"2", b"", b"2.25", b"n", b"f", b"-1", b"\\x", b"2"),
]


class _CountingLibrary:
    """Count cell-accessor calls while forwarding to the real native library."""

    def __init__(self, lib: Any) -> None:
        self.lib = lib
        self.calls = 0

    def PQgetvalue(self, res: int, row: int, col: int) -> int:
        """Forward a native value-pointer lookup."""
        self.calls += 1
        return self.lib.PQgetvalue(res, row, col)

    def PQgetlength(self, res: int, row: int, col: int) -> int:
        """Forward a native cell-length lookup."""
        self.calls += 1
        return self.lib.PQgetlength(res, row, col)

    def PQgetisnull(self, res: int, row: int, col: int) -> int:
        """Forward a native nullness lookup."""
        self.calls += 1
        return self.lib.PQgetisnull(res, row, col)


class ResultTest(support.DatabaseTestCase):
    """Exercise result metadata, diagnostics, copied values and ownership."""

    def setUp(self) -> None:
        """Create isolated result fixtures and register explicit native cleanup."""
        super().setUp()
        self.conn: PGconn = PGconn.connect(self.conninfo.encode())
        self.addCleanup(self.conn.finish)
        self.assertEqual(self.conn.status, ConnStatus.OK)
        self.created: PGresult = self._run(
            b"create table rt (id int4 primary key, name varchar(10), "
            b"amount numeric(10,2), note text, flag bool, big int8, data bytea)"
        )
        self.inserted: PGresult = self._run(
            b"insert into rt values "
            b"(1, 'one', 1.50, null, true, 10000000000, '\\x00ff'), "
            b"(2, '', 2.25, 'n', false, -1, '')"
        )

    def _run(self, sql: bytes) -> PGresult:
        # Authorized correction: do not override unittest.TestCase.run.
        result = PGresult(
            self.conn._lib,
            self.conn._lib.PQexec(self.conn.pgconn_ptr, sql),
        )
        self.addCleanup(result.clear)
        return result

    def test_command_results(self) -> None:
        """Command tags and affected counts distinguish commands and empty SQL."""
        r = self.created
        self.assertEqual(r.status, ExecStatus.COMMAND_OK)
        self.assertEqual(r.command_status, b"CREATE TABLE")
        self.assertIsNone(r.command_tuples)
        self.assertEqual(r.ntuples, 0)
        self.assertEqual(r.nfields, 0)
        self.assertEqual(r.oid_value, 0)
        self.assertEqual(self.inserted.command_status, b"INSERT 0 2")
        self.assertEqual(self.inserted.command_tuples, 2)
        r = self._run(b"update rt set note = 'x' where id > 5")
        self.assertEqual(r.command_status, b"UPDATE 0")
        self.assertEqual(r.command_tuples, 0)
        r = self._run(b"delete from rt where id = 2")
        self.assertEqual(r.command_status, b"DELETE 1")
        self.assertEqual(r.command_tuples, 1)
        r = self._run(b"")
        self.assertEqual(r.status, ExecStatus.EMPTY_QUERY)
        self.assertEqual(r.command_status, b"")
        self.assertIsNone(r.command_tuples)

    def test_select_shape(self) -> None:
        """A text SELECT exposes its exact shape, tag and native pointer."""
        r = self._run(_SELECT)
        self.assertEqual(r.status, ExecStatus.TUPLES_OK)
        self.assertEqual(r.ntuples, 2)
        self.assertEqual(r.nfields, 8)
        self.assertEqual(r.binary_tuples, 0)
        self.assertEqual(r.command_status, b"SELECT 2")
        self.assertEqual(r.command_tuples, 2)
        self.assertEqual(r.nparams, 0)
        self.assertIsInstance(r.pgresult_ptr, int)

    def test_columns(self) -> None:
        """Column metadata preserves builtin OIDs and source-table identity."""
        r = self._run(_SELECT)
        self.assertEqual(
            [r.fname(i) for i in range(8)],
            [b"id", b"name", b"amount", b"note", b"flag", b"big", b"data", b"expr"],
        )
        self.assertIsNone(r.fname(8))
        self.assertIsNone(r.fname(-1))
        self.assertEqual(
            [r.ftype(i) for i in range(8)],
            [23, 1043, 1700, 25, 16, 20, 17, 23],
        )
        self.assertEqual(r.ftype(8), 0)
        self.assertEqual(
            [r.fmod(i) for i in range(8)],
            [-1, 14, 655366, -1, -1, -1, -1, -1],
        )
        self.assertEqual(
            [r.fsize(i) for i in range(8)], [4, -1, -1, -1, 1, 8, -1, 4]
        )
        self.assertEqual([r.fformat(i) for i in range(8)], [0, 0, 0, 0, 0, 0, 0, 0])
        self.assertEqual([r.ftablecol(i) for i in range(8)], [1, 2, 3, 4, 5, 6, 7, 0])
        for i in range(7):
            self.assertNotEqual(r.ftable(i), 0)
            self.assertEqual(r.ftable(i), r.ftable(0))
        self.assertEqual(r.ftable(7), 0)

    def test_rows(self) -> None:
        """Bulk reads preserve literal cells and clamp half-open row ranges."""
        r = self._run(_SELECT)
        self.assertEqual(r.get_rows(0, 2), _ROWS)
        self.assertEqual(r.get_rows(1, 99), r.get_rows(1, 2))
        self.assertEqual(r.get_rows(-5, 1), r.get_rows(0, 1))
        self.assertEqual(r.get_rows(2, 2), [])
        self.assertEqual(r.get_rows(1, 0), [])

    def test_get_value(self) -> None:
        """Cell reads distinguish SQL NULL, empty bytes and invalid indices."""
        r = self._run(_SELECT)
        self.assertEqual(r.get_value(0, 1), b"one")
        self.assertIsNone(r.get_value(0, 3))
        self.assertEqual(r.get_value(1, 1), b"")
        self.assertEqual(r.get_value(1, 6), b"\\x")
        self.assertIsNone(r.get_value(2, 0))
        self.assertIsNone(r.get_value(0, 8))
        self.assertIsNone(r.get_value(-1, 0))

    def test_no_rows(self) -> None:
        """An empty SELECT retains field metadata and a zero affected count."""
        r = self._run(b"select * from rt where false")
        self.assertEqual(r.status, ExecStatus.TUPLES_OK)
        self.assertEqual(r.ntuples, 0)
        self.assertEqual(r.nfields, 7)
        self.assertEqual(r.command_status, b"SELECT 0")
        self.assertEqual(r.command_tuples, 0)
        self.assertEqual(r.get_rows(0, 5), [])

    def test_error_result(self) -> None:
        """Missing-relation diagnostics retain exact English text and position."""
        r = self._run(b"select 1 from nosuch_table")
        self.assertEqual(r.status, ExecStatus.FATAL_ERROR)
        self.assertEqual(
            r.error_message,
            b'ERROR:  relation "nosuch_table" does not exist\n'
            b'LINE 1: select 1 from nosuch_table\n'
            b'                      ^\n',
        )
        self.assertEqual(
            r.get_error_message(),
            'ERROR:  relation "nosuch_table" does not exist\n'
            'LINE 1: select 1 from nosuch_table\n'
            '                      ^',
        )
        expected = (
            (DiagnosticField.SEVERITY, b"ERROR"),
            (DiagnosticField.SEVERITY_NONLOCALIZED, b"ERROR"),
            (DiagnosticField.SQLSTATE, b"42P01"),
            (DiagnosticField.MESSAGE_PRIMARY,
             b'relation "nosuch_table" does not exist'),
            (DiagnosticField.STATEMENT_POSITION, b"15"),
        )
        for field, value in expected:
            with self.subTest(field=field):
                self.assertEqual(r.error_field(field), value)
        for field in (
            DiagnosticField.MESSAGE_DETAIL, DiagnosticField.MESSAGE_HINT,
            DiagnosticField.CONTEXT, DiagnosticField.SCHEMA_NAME,
            DiagnosticField.TABLE_NAME, DiagnosticField.CONSTRAINT_NAME,
        ):
            with self.subTest(field=field):
                self.assertIsNone(r.error_field(field))
        self.assertEqual(r.ntuples, 0)
        self.assertEqual(r.nfields, 0)
        self.assertEqual(r.command_status, b"")
        self.assertIsNone(r.command_tuples)

    def test_constraint_error(self) -> None:
        """Duplicate-key diagnostics identify the schema, table and constraint."""
        r = self._run(
            b"insert into rt values (1, 'dup', 0, null, null, null, null)"
        )
        expected = (
            (DiagnosticField.SQLSTATE, b"23505"),
            (DiagnosticField.MESSAGE_PRIMARY,
             b'duplicate key value violates unique constraint "rt_pkey"'),
            (DiagnosticField.MESSAGE_DETAIL, b"Key (id)=(1) already exists."),
            (DiagnosticField.SCHEMA_NAME, b"public"),
            (DiagnosticField.TABLE_NAME, b"rt"),
            (DiagnosticField.CONSTRAINT_NAME, b"rt_pkey"),
        )
        for field, value in expected:
            with self.subTest(field=field):
                self.assertEqual(r.error_field(field), value)
        self.assertEqual(
            r.error_message,
            b'ERROR:  duplicate key value violates unique constraint "rt_pkey"\n'
            b'DETAIL:  Key (id)=(1) already exists.\n',
        )

    def test_ok_result_has_no_error(self) -> None:
        """Successful results expose no diagnostics and the decoded fallback."""
        r = self._run(b"select 1")
        self.assertEqual(r.error_message, b"")
        self.assertIsNone(r.error_field(DiagnosticField.SQLSTATE))
        self.assertEqual(r.get_error_message(), "no error details available")

    def test_clear(self) -> None:
        """Repeated clear invalidates access safely with documented defaults."""
        r = self._run(b"select 1")
        r.clear()
        r.clear()
        self.assertIsNone(r.pgresult_ptr)
        self.assertEqual(r.error_message, b"")
        self.assertIsNone(r.error_field(67))
        self.assertIsNone(r.command_status)
        self.assertIsNone(r.command_tuples)
        self.assertIsNone(r.fname(0))
        self.assertEqual(r.ftype(0), 0)
        self.assertIsNone(r.get_value(0, 0))
        self.assertEqual(r.get_rows(0, 1), [])
        self.assertEqual(r.status, ExecStatus.FATAL_ERROR)
        self.assertEqual(r.ntuples, 0)

    def test_repr(self) -> None:
        """The representation identifies the result class and named status."""
        self.assertTrue(
            repr(self._run(b"select 1")).startswith(
                "<stuntgres.pq.PGresult [TUPLES_OK] at 0x"
            )
        )

    def test_outlives_connection(self) -> None:
        """Owned results remain readable after their connection is finished."""
        r = self._run(b"select 1")
        self.conn.finish()
        self.assertEqual(r.get_rows(0, 1), [(b"1",)])

    def test_borrowed_result_is_not_freed(self) -> None:
        """Clearing a borrowed wrapper leaves native memory for its owner."""
        lib = self.conn._lib
        raw = lib.PQexec(self.conn.pgconn_ptr, b"select 1")
        owned = PGresult(lib, raw)
        self.addCleanup(owned.clear)
        borrowed = PGresult(lib, raw, owned=False)
        self.addCleanup(borrowed.clear)
        borrowed.clear()
        self.assertEqual(owned.get_value(0, 0), b"1")

    def test_detach_invalidates_without_freeing(self) -> None:
        """Detaching clears pgresult_ptr without invoking PQclear."""
        lib = self.conn._lib
        raw = lib.PQexec(self.conn.pgconn_ptr, b"select 1")
        owned = PGresult(lib, raw)
        self.addCleanup(owned.clear)
        borrowed = PGresult(lib, raw, owned=False)
        borrowed.detach()
        borrowed.detach()
        borrowed.clear()
        self.assertIsNone(borrowed.pgresult_ptr)
        self.assertEqual(owned.get_value(0, 0), b"1")

        fake_lib = mock.Mock()
        detached_owned = PGresult(fake_lib, 789, owned=True)
        detached_owned.detach()
        detached_owned.detach()
        detached_owned.clear()
        self.assertIsNone(detached_owned.pgresult_ptr)
        fake_lib.PQclear.assert_not_called()

    def test_read_rows_calls(self) -> None:
        """The real bulk reader makes exactly two native calls per cell."""
        r = self._run(_SELECT)
        lib = _CountingLibrary(self.conn._lib)
        self.assertEqual(_rows.read_rows(lib, r.pgresult_ptr, 0, 2, 8), _ROWS)
        self.assertEqual(lib.calls, 32)
