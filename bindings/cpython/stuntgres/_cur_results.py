"""Checking the results of a statement before a cursor shows them."""
from __future__ import annotations

from typing import TYPE_CHECKING, Callable

from . import errors as e
from . import generators
from ._diagnostic import error_from_result
from ._gentypes import PQGen, Wait
from .pq import ExecStatus

if TYPE_CHECKING:
    from .pq import PGconn, PGresult

_DONE = (ExecStatus.TUPLES_OK, ExecStatus.COMMAND_OK, ExecStatus.EMPTY_QUERY)
_FAILED = (
    ExecStatus.FATAL_ERROR, ExecStatus.NONFATAL_ERROR, ExecStatus.BAD_RESPONSE,
)
_COPY = (ExecStatus.COPY_IN, ExecStatus.COPY_OUT, ExecStatus.COPY_BOTH)


def _exec_and_check(
    pgconn: PGconn, send_fn: Callable[[], None]
) -> PQGen[list[PGresult]]:
    """Send one command, collect its results, and validate them."""
    send_fn()
    results = yield from generators.execute(pgconn)
    yield from check_results(pgconn, results)
    return results


def check_results(pgconn: PGconn, results: list[PGresult]) -> PQGen[None]:
    """Raise for the first result that is no finished statement.

    Before raising, every result is released; a COPY that the statement
    started is abandoned first, so that the session can take commands again.
    """
    error: Exception | None = None
    if not results:
        error = e.InternalError("the statement returned no result")
    for result in results:
        status = result.status
        if status in _DONE:
            continue
        if status in _FAILED:
            error = error_from_result(result, pgconn._encoding)
        elif status in _COPY:
            yield from end_copy(pgconn, status)
            error = e.ProgrammingError(
                "COPY cannot be run with execute() or executemany()"
            )
        else:
            name = ExecStatus(status).name
            error = e.InternalError(f"unexpected result status {name}")
        break
    if error is not None:
        for result in results:
            result.clear()
        raise error


def end_copy(pgconn: PGconn, status: int) -> PQGen[None]:
    """Abandon the COPY the session is in and collect what follows it."""
    while status in _COPY:
        if status == ExecStatus.COPY_IN:
            while pgconn.put_copy_end(b"COPY is not supported by execute()") == 0:
                yield Wait.W
            yield from generators.send(pgconn)
        elif status == ExecStatus.COPY_OUT:
            while True:
                count, _data = pgconn.get_copy_data(1)
                if count < 0:
                    break
                if count == 0 and (yield Wait.R):
                    pgconn.consume_input()
        else:
            pgconn.finish()
            return
        more = yield from generators.fetch_many(pgconn)
        status = more[-1].status if more else ExecStatus.COMMAND_OK
        for result in more:
            result.clear()
