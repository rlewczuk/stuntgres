"""Shared connection types, constants and package logger."""
from __future__ import annotations

import enum
import logging
import time
from typing import NamedTuple, Union

Buffer = Union[bytes, bytearray, memoryview]

logger = logging.getLogger("stuntgres")

# Seconds an interrupted statement gets to end after its cancel request.
CANCEL_TIMEOUT = 5.0
# Longest single wait of notifies(): it lets go of the connection this often.
NOTIFY_INTERVAL = 0.1


class IsolationLevel(enum.IntEnum):
    """The isolation levels a transaction can be started with."""

    READ_UNCOMMITTED = 1
    READ_COMMITTED = 2
    REPEATABLE_READ = 3
    SERIALIZABLE = 4


class Notify(NamedTuple):
    """A notification received from the server (LISTEN / NOTIFY)."""

    channel: str
    payload: str
    pid: int


class NotifyWindow:
    """Bookkeeping of one notifies() call: how many more, how much longer."""

    def __init__(self, timeout: float | None, stop_after: int | None) -> None:
        self.deadline = None if timeout is None else time.monotonic() + timeout
        self.stop_after = stop_after
        self.count = 0
        self.expired = False

    def full(self) -> bool:
        """True when stop_after notifications were handed out."""
        return self.stop_after is not None and self.count >= self.stop_after

    def interval(self) -> float:
        """Seconds the next wait may take; marks the window expired at the end."""
        if self.deadline is None:
            return NOTIFY_INTERVAL
        left = self.deadline - time.monotonic()
        if left <= 0:
            self.expired = True
            return 0.0
        return min(left, NOTIFY_INTERVAL)
