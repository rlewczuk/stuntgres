from __future__ import annotations

import select
import time

from . import errors as e
from ._gentypes import PQGen, PQGenConn, RV, Ready, Wait

_MASKS = {
    Wait.R: select.POLLIN,
    Wait.W: select.POLLOUT,
    Wait.RW: select.POLLIN | select.POLLOUT,
}
_ERRORS = select.POLLERR | select.POLLHUP | select.POLLNVAL


def _slice(deadline: float | None, interval: float | None) -> float | None:
    if deadline is None:
        return interval
    left = deadline - time.monotonic()
    if left <= 0:
        raise e.WaitTimeout("timeout expired")
    return left if interval is None else min(left, interval)


def _poll_once(fileno: int, wait: int, seconds: float | None) -> int:
    poller = select.poll()
    poller.register(fileno, _MASKS[Wait(wait)])
    events = poller.poll(None if seconds is None else max(0.0, seconds) * 1000.0)
    if not events:
        return Ready.NONE
    ev = events[0][1]
    if ev & _ERRORS:
        return int(wait)
    ready = 0
    if ev & select.POLLIN:
        ready |= Ready.R
    if ev & select.POLLOUT:
        ready |= Ready.W
    return ready


def wait(
    gen: PQGen[RV],
    fileno: int,
    *,
    timeout: float | None = None,
    interval: float | None = None,
) -> RV:
    """Drive an operation on one descriptor, always closing the generator.

    Timeout bounds the whole call; empty intervals send zero readiness.
    The descriptor remains owned by the caller.
    """
    deadline = None if timeout is None else time.monotonic() + timeout
    try:
        wanted = next(gen)
        while True:
            ready = _poll_once(fileno, wanted, _slice(deadline, interval))
            wanted = gen.send(ready)
    except StopIteration as stopped:
        return stopped.value
    finally:
        gen.close()


def wait_conn(
    gen: PQGenConn[RV],
    *,
    timeout: float | None = None,
    interval: float | None = None,
) -> RV:
    """Drive startup across descriptor changes, always closing the generator.

    Timeout bounds the whole call; empty intervals send zero readiness.
    No descriptor is read, written, or closed by this driver.
    """
    deadline = None if timeout is None else time.monotonic() + timeout
    try:
        fileno, wanted = next(gen)
        while True:
            ready = _poll_once(fileno, wanted, _slice(deadline, interval))
            fileno, wanted = gen.send(ready)
    except StopIteration as stopped:
        return stopped.value
    finally:
        gen.close()
