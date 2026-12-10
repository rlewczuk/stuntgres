from __future__ import annotations

import asyncio
import time
from collections.abc import Callable
from typing import Any

from . import errors as e
from ._gentypes import PQGen, PQGenConn, Ready, RV, Wait

INTERRUPTED: tuple[type[BaseException], ...] = (
    asyncio.CancelledError,
    KeyboardInterrupt,
)


def _slice(deadline: float | None, interval: float | None) -> float | None:
    if deadline is None:
        return interval
    left = deadline - time.monotonic()
    if left <= 0:
        raise e.WaitTimeout("timeout expired")
    return left if interval is None else min(left, interval)


async def _ready_once(fileno: int, wait: int, seconds: float | None) -> int:
    loop = asyncio.get_running_loop()
    fut: asyncio.Future[int] = loop.create_future()

    def wake(flag: int) -> None:
        if not fut.done():
            fut.set_result(flag)

    reading = bool(wait & Wait.R)
    writing = bool(wait & Wait.W)
    timer: asyncio.TimerHandle | None = None
    try:
        if reading:
            loop.add_reader(fileno, wake, Ready.R)
        if writing:
            loop.add_writer(fileno, wake, Ready.W)
        if seconds is not None:
            timer = loop.call_later(max(0.0, seconds), wake, Ready.NONE)
        return await fut
    finally:
        if timer is not None:
            timer.cancel()
        if reading:
            loop.remove_reader(fileno)
        if writing:
            loop.remove_writer(fileno)


async def wait_async(
    gen: PQGen[RV], fileno: int, *, timeout: float | None = None,
    interval: float | None = None,
) -> RV:
    """Drive a protocol generator, closing it on completion or interruption.

    Timeout bounds the whole call; interval expiry sends Ready.NONE. Neither
    timeout nor task cancellation cancels the underlying SQL statement.
    """
    deadline = None if timeout is None else time.monotonic() + timeout
    try:
        wanted = next(gen)
        while True:
            ready = await _ready_once(fileno, wanted, _slice(deadline, interval))
            wanted = gen.send(ready)
    except StopIteration as done:
        return done.value
    finally:
        gen.close()


async def wait_conn_async(
    gen: PQGenConn[RV], *, timeout: float | None = None,
    interval: float | None = None,
) -> RV:
    """Drive a connection generator whose descriptor can change each yield.

    Timeout bounds the whole call, including descriptor changes. Temporary loop
    registrations and the generator are released on every exit.
    """
    deadline = None if timeout is None else time.monotonic() + timeout
    try:
        fileno, wanted = next(gen)
        while True:
            ready = await _ready_once(fileno, wanted, _slice(deadline, interval))
            fileno, wanted = gen.send(ready)
    except StopIteration as done:
        return done.value
    finally:
        gen.close()


def make_lock() -> asyncio.Lock:
    """Return a connection lock for asyncio operations."""
    return asyncio.Lock()


async def finish_locked(
    lock: asyncio.Lock, cancel: Callable[[], None], finish: Callable[[], None]
) -> None:
    """Cancel any in-flight operation holding lock, then run finish under lock."""
    if lock.locked():
        cancel()
    async with lock:
        finish()


def assign_attr(conn: Any, name: str, value: Any) -> None:
    """Reject synchronous property assignment on an async connection."""
    raise AttributeError(
        f"'{name}' cannot be assigned on an async connection:"
        f" use 'await connection.set_{name}(value)'"
    )
