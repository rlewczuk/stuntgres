"""Database test case of the adaptation layer: a cursor's central path in small."""
from __future__ import annotations

from typing import Any

from stuntgres import _queries
from stuntgres import errors as e
from stuntgres import pq
from stuntgres._transformer import Transformer
from tests import support
from tests.adapt_util import FakeConnection


class AdaptTestCase(support.DatabaseTestCase):
    """Convert, dump, execute through pq and load, on a database of its own."""

    def setUp(self) -> None:
        super().setUp()
        self.pgconn = pq.PGconn.connect(self.conninfo.encode())
        self.addCleanup(self.pgconn.finish)
        self.assertEqual(self.pgconn.status, 0, self.pgconn.error_message)
        self.context = FakeConnection(self.pgconn)
        self.oids: list[int] = []

    def query(self, query: Any, params: Any = None) -> list[tuple[Any, ...]] | None:
        """Run one statement; return its rows as Python objects (None: no rows)."""
        tx = Transformer(self.context)
        sql, values = _queries.prepare(query, params, tx.encoding)
        if values is None:
            result = self.pgconn.exec_(sql)
        else:
            dumped, oids = tx.dump_sequence(values)
            result = self.pgconn.exec_params(sql, dumped, oids)
        if result.status == pq.ExecStatus.COMMAND_OK:
            return None
        if result.status != pq.ExecStatus.TUPLES_OK:
            state = result.error_field(pq.DiagnosticField.SQLSTATE) or b"?"
            text = result.error_field(pq.DiagnosticField.MESSAGE_PRIMARY) or b""
            raise e.DatabaseError(f"{state.decode()}: {text.decode()}")
        tx.set_pgresult(result)
        self.oids = [result.ftype(i) for i in range(result.nfields)]
        return tx.load_rows(0, result.ntuples)

    def one(self, query: Any, params: Any = None) -> tuple[Any, ...]:
        """Run a statement that returns exactly one row; return that row."""
        rows = self.query(query, params)
        assert rows is not None and len(rows) == 1, rows
        return rows[0]

    def fails(self, cls: type, message: str, query: Any, params: Any = None) -> None:
        """Assert that the statement raises exactly `cls` with this message."""
        with self.assertRaises(cls) as caught:
            self.query(query, params)
        self.assertIs(type(caught.exception), cls)
        self.assertEqual(str(caught.exception), message)
