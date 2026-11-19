from __future__ import annotations

import enum
from typing import Generator, Tuple, TypeVar, Union


class Wait(enum.IntEnum):
    """Readiness requested by a nonblocking operation generator."""

    R = 1
    W = 2
    RW = 3


class Ready(enum.IntEnum):
    """Readiness delivered to a nonblocking operation generator."""

    NONE = 0
    R = 1
    W = 2
    RW = 3


RV = TypeVar("RV")
PQGen = Generator[Wait, Union[Ready, int], RV]
PQGenConn = Generator[Tuple[int, Wait], Union[Ready, int], RV]
