"""Helpers of the DB-API tests: closed connections, SQL without a cursor."""
from __future__ import annotations

from typing import Any

from stuntgres import pq
from stuntgres.connection import Connection
from tests import support


def run(conn: Connection, sql: str) -> list[tuple[bytes | None, ...]]:
    """Run one statement the way a cursor does: implicit BEGIN, then send it."""
    with conn.lock:
        conn.wait(conn._start_query())
        command = sql.encode(conn.pgconn._encoding)
        result = conn.wait(conn._exec_command(command))
    return result.get_rows(0, result.ntuples)


def status(conn: Any) -> str:
    """The name of the session's transaction status."""
    with conn.lock:
        return pq.TransactionStatus(conn.pgconn.transaction_status).name


class ConnTestCase(support.DatabaseTestCase):
    """A database test whose connections are closed when the test ends."""

    def connect(self, **kwargs: Any) -> Connection:
        """Connect to the test's database."""
        conn = Connection.connect(self.conninfo, **kwargs)
        self.addCleanup(conn.close)
        return conn

    def raw_notices(self, conn: Connection) -> list[bytes]:
        """Collect the SQLSTATE of every notice, below the notice handlers."""
        seen: list[bytes] = []

        def collect(result: Any) -> None:
            seen.append(result.error_field(pq.DiagnosticField.SQLSTATE))

        conn.pgconn.notice_handler = collect
        return seen
