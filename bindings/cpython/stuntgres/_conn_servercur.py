"""Connection.cursor(name): the class of named cursors."""
from __future__ import annotations

from typing import Any

from .server_cursor import ServerCursor

EXPORTS: tuple[str, ...] = ("ServerCursor",)


class ServerCursorMixin:
    """Members of Connection: named cursors."""

    # What cursor(name) calls; assign another callable to change it.
    server_cursor_factory: Any = ServerCursor
