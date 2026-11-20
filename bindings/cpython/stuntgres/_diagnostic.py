"""Diagnostics of a server message and the conversion of error results."""
from __future__ import annotations

from typing import TYPE_CHECKING

from . import _sqlstates
from . import errors as e
from .pq import DiagnosticField

if TYPE_CHECKING:
    from .pq import PGresult


class ErrorInfo:
    """The fields and the text of an error or notice, copied out of a result.

    An exception keeps this copy instead of the native result, so the result is
    released at once and the exception can be pickled.
    """

    def __init__(
        self, fields: dict[int, bytes], message: bytes, encoding: str = "utf-8"
    ) -> None:
        self.fields = fields
        self.message = message
        self.encoding = encoding

    @classmethod
    def from_result(cls, result: PGresult, encoding: str = "utf-8") -> ErrorInfo:
        """Copy every diagnostic field and the message of a result."""
        fields: dict[int, bytes] = {}
        for code in DiagnosticField:
            value = result.error_field(code)
            if value is not None:
                fields[int(code)] = value
        return cls(fields, result.error_message, encoding)

    def error_field(self, fieldcode: int) -> bytes | None:
        """Return one diagnostic field, None when the message has none."""
        return self.fields.get(int(fieldcode))

    def text(self) -> str:
        """Return the message as libpq formats it, without the severity."""
        text = self.message.decode(self.encoding, "replace").rstrip("\n")
        severity = self.fields.get(DiagnosticField.SEVERITY)
        if severity is not None:
            prefix = severity.decode(self.encoding, "replace") + ":  "
            if text.startswith(prefix):
                text = text[len(prefix):]
        return text or "no error details available"


def _field(code: int, doc: str) -> property:
    def get(self: Diagnostic) -> str | None:
        return self._text(code)

    return property(get, doc=doc)


class Diagnostic:
    """The fields of an error or notice the server reported, as text or None."""

    __module__ = "stuntgres.errors"

    def __init__(self, info: ErrorInfo | None = None) -> None:
        self._info = info

    def _text(self, code: int) -> str | None:
        if self._info is None:
            return None
        raw = self._info.error_field(code)
        if raw is None:
            return None
        return raw.decode(self._info.encoding, "replace")

    severity = _field(DiagnosticField.SEVERITY, "Severity, possibly localized.")
    severity_nonlocalized = _field(
        DiagnosticField.SEVERITY_NONLOCALIZED, "Severity, never localized."
    )
    sqlstate = _field(DiagnosticField.SQLSTATE, "The SQLSTATE code.")
    message_primary = _field(DiagnosticField.MESSAGE_PRIMARY, "The primary message.")
    message_detail = _field(DiagnosticField.MESSAGE_DETAIL, "The detail message.")
    message_hint = _field(DiagnosticField.MESSAGE_HINT, "The hint.")
    statement_position = _field(
        DiagnosticField.STATEMENT_POSITION, "Error position in the statement."
    )
    internal_position = _field(
        DiagnosticField.INTERNAL_POSITION, "Error position in the internal query."
    )
    internal_query = _field(DiagnosticField.INTERNAL_QUERY, "The internal query.")
    context = _field(DiagnosticField.CONTEXT, "The call stack of the message.")
    schema_name = _field(DiagnosticField.SCHEMA_NAME, "Schema of the object.")
    table_name = _field(DiagnosticField.TABLE_NAME, "Table of the object.")
    column_name = _field(DiagnosticField.COLUMN_NAME, "Column of the object.")
    datatype_name = _field(DiagnosticField.DATATYPE_NAME, "Data type of the object.")
    constraint_name = _field(DiagnosticField.CONSTRAINT_NAME, "Constraint name.")
    source_file = _field(DiagnosticField.SOURCE_FILE, "Source file of the server.")
    source_line = _field(DiagnosticField.SOURCE_LINE, "Source line of the server.")
    source_function = _field(
        DiagnosticField.SOURCE_FUNCTION, "Source function of the server."
    )


def error_from_result(result: PGresult, encoding: str = "utf-8") -> e.Error:
    """Build the exception for a result with an error status.

    The class is chosen by SQLSTATE. A result without SQLSTATE was made by the
    client library (for example for a lost connection): OperationalError.
    """
    info = ErrorInfo.from_result(result, encoding)
    raw = info.error_field(DiagnosticField.SQLSTATE)
    if raw is None:
        return e.OperationalError(info.text(), pgresult=info)  # type: ignore[arg-type]
    sqlstate = raw.decode("ascii", "replace")
    cls = _sqlstates.class_for(sqlstate)
    error = cls(info.text(), pgresult=info)  # type: ignore[arg-type]
    if cls.sqlstate is None:
        error.sqlstate = sqlstate
    return error


def _diagnostic_of(error: e.Error) -> Diagnostic:
    info = error.pgresult
    return Diagnostic(info if isinstance(info, ErrorInfo) else None)


# stuntgres/errors.py is never edited: its extension points are filled here.
e._diag_factory = _diagnostic_of
e.Diagnostic = Diagnostic  # type: ignore[attr-defined]
