"""Cluster control: what libspq offers beyond PostgreSQL's client library.

Every function here needs libspq. With another library loaded (the test seam
of the loader) each raises NotSupportedError.
"""
from __future__ import annotations

from typing import Any, Union

from . import errors as e
from .pq import TransactionStatus

Buffer = Union[bytes, bytearray, memoryview]


def libspq_version() -> str:
    """Return the version of the libspq library in use, for example '0.1.0'."""
    from .pq import ext

    return ext.version().decode("ascii")


def drop_cluster(host: str = "localhost", port: int | str = 5432) -> None:
    """Forget the cluster the host and port name, with everything in it.

    Fails with OperationalError while a connection to the cluster is open.
    The next connection to the same name gets a new, empty cluster. Dropping
    a cluster that does not exist does nothing.
    """
    from .pq import ext

    ext.cluster_drop(str(host).encode("utf-8"), str(port).encode("ascii"))


def _check_idle(conn: Any, method: str) -> None:
    conn._check_open()
    status = conn.pgconn.transaction_status
    if status != TransactionStatus.IDLE:
        name = TransactionStatus(status).name
        raise e.ProgrammingError(
            f"{method}() cannot be used inside a transaction"
            f" (transaction status {name})"
        )


def _call(conn: Any, name: str, *args: Any) -> Any:
    """Run one extension function on the connection; the lock is held."""
    from .pq import ext

    try:
        return getattr(ext, name)(conn.pgconn, *args)
    finally:
        conn._note_status()


async def _call_async(conn: Any, name: str, *args: Any) -> Any:
    """Keep the caller's lock until its worker and status publication finish."""
    import asyncio

    future = asyncio.get_running_loop().run_in_executor(None, _call, conn, name, *args)

    try:
        return await asyncio.shield(future)
    except asyncio.CancelledError as cancelled:
        while not future.done():
            try:
                await asyncio.shield(future)
            except asyncio.CancelledError:
                pass
            except BaseException:
                break
        # Cancellation stays primary, but retrieve any terminal worker failure.
        try:
            future.result()
        except BaseException:
            pass
        raise cancelled

