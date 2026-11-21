"""AsyncConnection.cursor(name): the class of named cursors."""
from __future__ import annotations

from typing import Any

from .server_cursor_async import AsyncServerCursor

EXPORTS: tuple[str, ...] = ("AsyncServerCursor",)


class AsyncServerCursorMixin:
    """Members of AsyncConnection: named cursors."""

    # What cursor(name) calls; assign another callable to change it.
    server_cursor_factory: Any = AsyncServerCursor
