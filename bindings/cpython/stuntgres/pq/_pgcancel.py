from __future__ import annotations

import os
from ctypes import create_string_buffer
from typing import Any

from .. import errors as e


class PGcancel:
    """Own a cancellation handle independently of its connection."""

    __slots__ = ("_lib", "_ptr", "__weakref__")

    def __init__(self, lib: Any, ptr: int) -> None:
        """Store the library and the owned cancellation pointer."""
        self._lib = lib
        self._ptr = ptr

    def __del__(self) -> None:
        """Release a live handle only in its library's process."""
        if self._ptr is not None and os.getpid() == self._lib.pid:
            self.free()

    def free(self) -> None:
        """Release the cancellation handle at most once."""
        ptr, self._ptr = self._ptr, None
        if ptr is not None:
            self._lib.PQfreeCancel(ptr)

    def cancel(self) -> None:
        """Request cancellation, including while another thread uses the connection."""
        if self._ptr is None:
            raise e.OperationalError("the cancel object is freed")
        buf = create_string_buffer(256)
        if not self._lib.PQcancel(self._ptr, buf, len(buf)):
            text = buf.value.decode("utf-8", "replace").rstrip("\n")
            raise e.OperationalError(f"cancel failed: {text}")
