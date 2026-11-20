from __future__ import annotations

from . import errors as e
from ._gentypes import PQGen, PQGenConn, Ready, Wait
from .pq import (
    ConnStatus,
    ExecStatus,
    PGconn,
    PGnotify,
    PGresult,
    PollingStatus,
    TransactionStatus,
    error_message,
)

_COPY_STATES = (ExecStatus.COPY_IN, ExecStatus.COPY_OUT, ExecStatus.COPY_BOTH)


def connect(conninfo: bytes) -> PQGenConn[PGconn]:
    """Establish a nonblocking connection, releasing it unless ownership transfers."""
    conn = PGconn.connect_start(conninfo)
    done = False
    try:
        while True:
            if conn.status == ConnStatus.BAD:
                raise e.OperationalError(
                    f"connection failed: {error_message(conn)}", pgconn=conn
                )
            status = conn.connect_poll()
            if status == PollingStatus.OK:
                break
            if status == PollingStatus.READING:
                wanted = Wait.R
            elif status == PollingStatus.WRITING:
                wanted = Wait.W
            elif status == PollingStatus.FAILED:
                raise e.OperationalError(
                    f"connection failed: {error_message(conn)}", pgconn=conn
                )
            else:
                raise e.InternalError(
                    f"unexpected connection poll status: {status}", pgconn=conn
                )
            while not (yield conn.socket, wanted):
                pass
        conn.nonblocking = 1
        done = True
        return conn
    finally:
        if not done:
            conn.finish()


def send(pgconn: PGconn) -> PQGen[None]:
    """Flush a previously sent query, consuming readable input to permit progress."""
    while pgconn.flush() != 0:
        ready = yield Wait.RW
        while not ready:
            ready = yield Wait.RW
        if ready & Ready.R:
            pgconn.consume_input()


def fetch(pgconn: PGconn) -> PQGen[PGresult | None]:
    """Return the next owned result once ready, delivering queued notifications."""
    while pgconn.is_busy():
        while not (yield Wait.R):
            pass
        pgconn.consume_input()
        _deliver_notifies(pgconn)
    _deliver_notifies(pgconn)
    return pgconn.get_result()


def fetch_many(pgconn: PGconn) -> PQGen[list[PGresult]]:
    """Collect owned results in order, stopping at completion or a COPY boundary."""
    results: list[PGresult] = []
    while True:
        result = yield from fetch(pgconn)
        if result is None:
            return results
        results.append(result)
        if result.status in _COPY_STATES:
            return results


def execute(pgconn: PGconn) -> PQGen[list[PGresult]]:
    """Flush a previously sent query and collect its results through any COPY start."""
    yield from send(pgconn)
    return (yield from fetch_many(pgconn))


def notifies(pgconn: PGconn) -> PQGen[list[PGnotify]]:
    """Wait once for input, then return and deliver all available notifications."""
    ready = yield Wait.R
    if ready:
        pgconn.consume_input()
    found: list[PGnotify] = []
    while True:
        notify = pgconn.notifies()
        if notify is None:
            return found
        found.append(notify)
        if pgconn.notify_handler is not None:
            pgconn.notify_handler(notify)


def _deliver_notifies(pgconn: PGconn) -> None:
    """Drain queued notifications, invoking the current handler when installed."""
    while True:
        notify = pgconn.notifies()
        if notify is None:
            return
        if pgconn.notify_handler is not None:
            pgconn.notify_handler(notify)


def cancel(pgconn: PGconn) -> PQGen[list[PGresult]]:
    """Cancel an active command, free its independent handle and collect results."""
    if pgconn.transaction_status != TransactionStatus.ACTIVE:
        return []
    handle = pgconn.get_cancel()
    try:
        handle.cancel()
    finally:
        handle.free()
    return (yield from fetch_many(pgconn))
