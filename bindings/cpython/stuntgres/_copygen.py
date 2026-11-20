"""Sans-IO generators of the COPY data transfer."""
from __future__ import annotations

from typing import TYPE_CHECKING

from . import generators
from ._gentypes import PQGen, Ready, Wait

if TYPE_CHECKING:
    from .pq import PGconn, PGresult


def copy_write(pgconn: PGconn, data: bytes) -> PQGen[None]:
    """Queue one block of COPY FROM STDIN data and flush it to the server."""
    while pgconn.put_copy_data(data) == 0:
        yield from _wait_writable(pgconn)
    yield from generators.send(pgconn)


def copy_end(pgconn: PGconn, error: bytes | None = None) -> PQGen["list[PGresult]"]:
    """End COPY FROM STDIN and return the results that follow.

    With `error` the server aborts the COPY and reports that text.
    """
    while pgconn.put_copy_end(error) == 0:
        yield from _wait_writable(pgconn)
    yield from generators.send(pgconn)
    return (yield from generators.fetch_many(pgconn))


def copy_read(pgconn: PGconn) -> PQGen["bytes | list[PGresult]"]:
    """Return the next row of COPY TO STDOUT, or the results at its end."""
    while True:
        count, data = pgconn.get_copy_data(1)
        if count != 0:
            break
        ready = yield Wait.R
        if ready:
            pgconn.consume_input()
    if count > 0:
        return bytes(data)
    return (yield from generators.fetch_many(pgconn))


def _wait_writable(pgconn: PGconn) -> PQGen[None]:
    """Wait until the socket takes more; read what arrives meanwhile."""
    ready = yield Wait.RW
    while not ready:
        ready = yield Wait.RW
    if ready & Ready.R:
        pgconn.consume_input()
