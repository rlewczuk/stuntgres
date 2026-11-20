"""Tests of the diagnostics object and of the conversion of error results."""
from __future__ import annotations

import os
import pickle
import socket
import unittest
from typing import Any

from stuntgres import _sqlstates
from stuntgres import errors as e
from stuntgres import pq
from stuntgres._diagnostic import Diagnostic, ErrorInfo, error_from_result
from tests import support

F = pq.DiagnosticField
NAMES = (
    "severity", "severity_nonlocalized", "sqlstate", "message_primary",
    "message_detail", "message_hint", "statement_position", "internal_position",
    "internal_query", "context", "schema_name", "table_name", "column_name",
    "datatype_name", "constraint_name", "source_file", "source_line",
    "source_function",
)


class FakeResult:
    """What ErrorInfo.from_result reads of a pq.PGresult."""

    def __init__(self, fields: dict[int, bytes], message: bytes) -> None:
        self.fields = fields
        self.error_message = message

    def error_field(self, fieldcode: int) -> bytes | None:
        return self.fields.get(int(fieldcode))


def fake(sqlstate: bytes | None, message: bytes, **more: bytes) -> Any:
    fields = {int(F.SEVERITY): b"ERROR", int(F.MESSAGE_PRIMARY): b"boom"}
    if sqlstate is not None:
        fields[int(F.SQLSTATE)] = sqlstate
    for name, value in more.items():
        fields[int(F[name])] = value
    return FakeResult(fields, message)


class DiagnosticUnitTest(unittest.TestCase):
    def test_empty(self) -> None:
        diag = Diagnostic()
        for name in NAMES:
            self.assertIsNone(getattr(diag, name), name)

    def test_every_field(self) -> None:
        fields = {int(code): code.name.lower().encode() for code in F}
        diag = Diagnostic(ErrorInfo(fields, b""))
        self.assertEqual(len(F), 18)
        for name in NAMES:
            self.assertEqual(getattr(diag, name), name, name)

    def test_fields_are_decoded(self) -> None:
        fields = {int(F.MESSAGE_PRIMARY): b"za\xbf\xf3\xb3\xe6"}
        info = ErrorInfo(fields, b"", "iso8859-2")
        self.assertEqual(
            Diagnostic(info).message_primary, "za\u017c\u00f3\u0142\u0107"
        )
        info = ErrorInfo({int(F.MESSAGE_PRIMARY): b"\xff"}, b"")
        self.assertEqual(Diagnostic(info).message_primary, "\ufffd")

    def test_module(self) -> None:
        self.assertEqual(Diagnostic.__module__, "stuntgres.errors")
        self.assertIs(e.Diagnostic, Diagnostic)  # type: ignore[attr-defined]
        self.assertIsNotNone(e._diag_factory)

    def test_error_class_and_text(self) -> None:
        error = error_from_result(fake(b"23505", b"ERROR:  boom\nDETAIL:  d\n"))
        self.assertIs(type(error), _sqlstates.lookup("23505"))
        self.assertEqual(str(error), "boom\nDETAIL:  d")
        self.assertEqual(error.sqlstate, "23505")
        self.assertNotIn("sqlstate", vars(error))
        self.assertEqual(error.diag.sqlstate, "23505")
        self.assertEqual(error.diag.message_primary, "boom")
        self.assertIsNone(error.pgconn)

    def test_unknown_sqlstate(self) -> None:
        error = error_from_result(fake(b"23999", b"ERROR:  boom\n"))
        self.assertIs(type(error), e.IntegrityError)
        self.assertEqual(error.sqlstate, "23999")
        self.assertIsNone(e.IntegrityError.sqlstate)
        error = error_from_result(fake(b"ZZ123", b"ERROR:  boom\n"))
        self.assertIs(type(error), e.DatabaseError)
        self.assertEqual(error.sqlstate, "ZZ123")

    def test_no_sqlstate_is_a_client_side_failure(self) -> None:
        result = FakeResult({}, b"server closed the connection unexpectedly\n")
        error = error_from_result(result)  # type: ignore[arg-type]
        self.assertIs(type(error), e.OperationalError)
        self.assertEqual(str(error), "server closed the connection unexpectedly")
        self.assertIsNone(error.sqlstate)
        self.assertIsNone(error.diag.sqlstate)

    def test_text(self) -> None:
        self.assertEqual(
            str(error_from_result(fake(b"22012", b""))), "no error details available"
        )
        fatal = fake(b"57P01", b"FATAL:  bye\n", SEVERITY=b"FATAL")
        self.assertEqual(str(error_from_result(fatal)), "bye")
        other = fake(b"22012", b"FEHLER:  boom\n")
        self.assertEqual(str(error_from_result(other)), "FEHLER:  boom")
        latin = fake(b"22012", b"ERROR:  \xe9\n")
        self.assertEqual(str(error_from_result(latin, "iso8859-1")), "\u00e9")

    def test_error_without_result(self) -> None:
        error = e.OperationalError("lost")
        self.assertIsInstance(error.diag, Diagnostic)
        self.assertIsNone(error.diag.sqlstate)
        self.assertIsNone(error.diag.message_primary)

    def test_pickle(self) -> None:
        error = error_from_result(
            fake(b"23505", b"ERROR:  boom\n", CONSTRAINT_NAME=b"c1")
        )
        copy = pickle.loads(pickle.dumps(error))
        self.assertIs(type(copy), _sqlstates.lookup("23505"))
        self.assertEqual(str(copy), "boom")
        self.assertEqual(copy.sqlstate, "23505")
        self.assertEqual(copy.diag.constraint_name, "c1")
        self.assertEqual(copy.diag.severity, "ERROR")
        self.assertIsInstance(copy.pgresult, ErrorInfo)


class DiagnosticTest(support.DatabaseTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.pgconn = pq.PGconn.connect(self.conninfo.encode())
        self.addCleanup(self.pgconn.finish)
        self.assertEqual(self.pgconn.status, 0, self.pgconn.error_message)

    def run_sql(self, sql: str) -> None:
        result = self.pgconn.exec_(sql.encode())
        self.assertEqual(result.status, pq.ExecStatus.COMMAND_OK, result.error_message)

    def error(self, sql: str) -> e.Error:
        result = self.pgconn.exec_(sql.encode())
        self.assertEqual(result.status, pq.ExecStatus.FATAL_ERROR)
        error = error_from_result(result)
        result.clear()
        return error

    def check(self, error: e.Error, name: str, base: type, text: str) -> Any:
        self.assertEqual(type(error).__name__, name)
        self.assertIsInstance(error, base)
        self.assertEqual(str(error), text)
        return error.diag

    def test_constraint_errors(self) -> None:
        self.run_sql(
            "create table t (id int primary key, v varchar(3) not null,"
            " n int check (n > 0))"
        )
        self.run_sql("insert into t values (1, 'a', 1)")
        diag = self.check(
            self.error("insert into t values (1, 'b', 1)"),
            "UniqueViolation", e.IntegrityError,
            'duplicate key value violates unique constraint "t_pkey"\n'
            "DETAIL:  Key (id)=(1) already exists.",
        )
        self.assertEqual(diag.severity, "ERROR")
        self.assertEqual(diag.severity_nonlocalized, "ERROR")
        self.assertEqual(diag.sqlstate, "23505")
        self.assertEqual(
            diag.message_primary,
            'duplicate key value violates unique constraint "t_pkey"',
        )
        self.assertEqual(diag.message_detail, "Key (id)=(1) already exists.")
        self.assertEqual(diag.schema_name, "public")
        self.assertEqual(diag.table_name, "t")
        self.assertEqual(diag.constraint_name, "t_pkey")
        self.assertIsNone(diag.column_name)
        self.assertIsNone(diag.message_hint)
        self.assertIsNone(diag.statement_position)
        diag = self.check(
            self.error("insert into t values (2, null, 1)"),
            "NotNullViolation", e.IntegrityError,
            'null value in column "v" of relation "t" violates not-null constraint\n'
            "DETAIL:  Failing row contains (2, null, 1).",
        )
        self.assertEqual(diag.column_name, "v")
        self.assertEqual(diag.table_name, "t")
        diag = self.check(
            self.error("insert into t values (2, 'b', 0)"),
            "CheckViolation", e.IntegrityError,
            'new row for relation "t" violates check constraint "t_n_check"\n'
            "DETAIL:  Failing row contains (2, b, 0).",
        )
        self.assertEqual(diag.constraint_name, "t_n_check")
        self.check(
            self.error("insert into t values (2, 'abcd', 1)"),
            "StringDataRightTruncation", e.DataError,
            "value too long for type character varying(3)",
        )

    def test_statement_errors(self) -> None:
        diag = self.check(
            self.error("select * from nosuch"), "UndefinedTable", e.ProgrammingError,
            'relation "nosuch" does not exist\n'
            "LINE 1: select * from nosuch\n"
            "                      ^",
        )
        self.assertEqual(diag.statement_position, "15")
        diag = self.check(
            self.error("selec 1"), "SyntaxError", e.ProgrammingError,
            'syntax error at or near "selec"\nLINE 1: selec 1\n        ^',
        )
        self.assertEqual(diag.statement_position, "1")
        self.check(
            self.error("select 1/0"), "DivisionByZero", e.DataError, "division by zero"
        )
        diag = self.check(
            self.error("select nosuch(1)"), "UndefinedFunction", e.ProgrammingError,
            "function nosuch(integer) does not exist\n"
            "LINE 1: select nosuch(1)\n"
            "               ^\n"
            "HINT:  No function matches the given name and argument types."
            " You might need to add explicit type casts.",
        )
        self.assertEqual(
            diag.message_hint,
            "No function matches the given name and argument types."
            " You might need to add explicit type casts.",
        )
        self.check(
            self.error("select 'x'::int"), "InvalidTextRepresentation", e.DataError,
            'invalid input syntax for type integer: "x"\n'
            "LINE 1: select 'x'::int\n"
            "               ^",
        )

    def test_raised_errors(self) -> None:
        error = self.error(
            "do $$ begin raise exception 'custom %', 1 using errcode = 'ZZ123',"
            " detail = 'd', hint = 'h'; end $$"
        )
        self.assertIs(type(error), e.DatabaseError)
        self.assertEqual(error.sqlstate, "ZZ123")
        self.assertEqual(
            str(error),
            "custom 1\nDETAIL:  d\nHINT:  h\n"
            "CONTEXT:  PL/pgSQL function inline_code_block line 1 at RAISE",
        )
        self.assertEqual(
            error.diag.context, "PL/pgSQL function inline_code_block line 1 at RAISE"
        )
        diag = self.check(
            self.error("do $$ begin raise exception 'plain'; end $$"),
            "RaiseException", e.ProgrammingError,
            "plain\nCONTEXT:  PL/pgSQL function inline_code_block line 1 at RAISE",
        )
        self.assertEqual(diag.sqlstate, "P0001")
        error = self.error(
            "do $$ begin raise exception using errcode = '23999',"
            " message = 'made up'; end $$"
        )
        self.assertIs(type(error), e.IntegrityError)
        self.assertEqual(error.sqlstate, "23999")
        diag = self.check(
            self.error("do $$ begin perform 1/0; end $$"),
            "DivisionByZero", e.DataError,
            'division by zero\nCONTEXT:  SQL statement "SELECT 1/0"\n'
            "PL/pgSQL function inline_code_block line 1 at PERFORM",
        )
        self.assertEqual(
            diag.context,
            'SQL statement "SELECT 1/0"\n'
            "PL/pgSQL function inline_code_block line 1 at PERFORM",
        )

    def test_source_fields_are_text_or_none(self) -> None:
        diag = self.error("select 1/0").diag
        for name in ("source_file", "source_line", "source_function"):
            self.assertIsInstance(getattr(diag, name), (str, type(None)), name)

    def test_the_exception_keeps_no_native_result(self) -> None:
        result = self.pgconn.exec_(b"select 1/0")
        error = error_from_result(result)
        result.clear()
        self.assertIsInstance(error.pgresult, ErrorInfo)
        self.assertEqual(error.diag.message_primary, "division by zero")
        copy = pickle.loads(pickle.dumps(error))
        self.assertEqual(type(copy).__name__, "DivisionByZero")
        self.assertEqual(copy.diag.sqlstate, "22012")

    @support.only_modes("oracle", "server")
    def test_lost_connection(self) -> None:
        peer = socket.socket(fileno=os.dup(self.pgconn.socket))
        peer.shutdown(socket.SHUT_RDWR)
        peer.close()
        result = self.pgconn.exec_(b"select 1")
        self.assertEqual(result.status, pq.ExecStatus.FATAL_ERROR)
        error = error_from_result(result)
        self.assertIs(type(error), e.OperationalError)
        self.assertIsNone(error.sqlstate)
        self.assertEqual(
            str(error),
            "server closed the connection unexpectedly\n"
            "\tThis probably means the server terminated abnormally\n"
            "\tbefore or while processing the request.",
        )
        self.assertEqual(self.pgconn.status, pq.ConnStatus.BAD)
