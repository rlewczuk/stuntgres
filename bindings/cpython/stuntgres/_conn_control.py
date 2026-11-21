"""Cluster control: what libspq offers beyond PostgreSQL's client library.

Every function here needs libspq. With another library loaded (the test seam
of the loader) each raises NotSupportedError.
"""
from __future__ import annotations

from typing import Any, Union

from . import errors as e
from .pq import TransactionStatus

Buffer = Union[bytes, bytearray, memoryview]

EXPORTS: tuple[str, ...] = ("drop_cluster", "libspq_version")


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


async def _await_control(future: Any) -> Any:
    """Keep the caller's lock until its worker and status publication finish."""
    import asyncio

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


class ControlMixin:
    """Members of Connection: reset, dump and restore of its database."""

    def reset_database(self: Any) -> None:
        """Remove every persistent object and all data of the database.

        The cluster, its roles, its other databases and this connection stay.
        """
        with self.lock:
            _check_idle(self, "reset_database")
            _call(self, "reset")

    def dump(self: Any) -> bytes:
        """Return the content of the database as bytes for restore()."""
        with self.lock:
            _check_idle(self, "dump")
            data: bytes = _call(self, "dump")
        return data

    def restore(self: Any, data: Buffer) -> None:
        """Replace the content of the database with a dump."""
        with self.lock:
            _check_idle(self, "restore")
            _call(self, "restore", bytes(data))


class AsyncControlMixin:
    """Members of AsyncConnection: reset, dump and restore of its database."""

    async def reset_database(self: Any) -> None:
        """Remove every persistent object and all data of the database.

        The cluster, its roles, its other databases and this connection stay.
        """
        import asyncio

        async with self.lock:
            _check_idle(self, "reset_database")
            loop = asyncio.get_running_loop()
            await _await_control(loop.run_in_executor(None, _call, self, "reset"))

    async def dump(self: Any) -> bytes:
        """Return the content of the database as bytes for restore()."""
        import asyncio

        async with self.lock:
            _check_idle(self, "dump")
            loop = asyncio.get_running_loop()
            data: bytes = await _await_control(
                loop.run_in_executor(None, _call, self, "dump")
            )
        return data

    async def restore(self: Any, data: Buffer) -> None:
        """Replace the content of the database with a dump."""
        import asyncio

        async with self.lock:
            _check_idle(self, "restore")
            loop = asyncio.get_running_loop()
            await _await_control(
                loop.run_in_executor(None, _call, self, "restore", bytes(data))
            )
