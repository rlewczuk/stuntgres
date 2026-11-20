"""Stub: handed to the parts of CPYTHON-DESIGN-FEATURES.

The classes are mixed into the connection and cursor classes; COPY, named
cursors, two-phase commit and cluster control add their members here.
"""
from __future__ import annotations

__all__: list[str] = []


class BaseConnectionFeatures:
    """Members shared by Connection and AsyncConnection."""


class ConnectionFeatures:
    """Members of Connection."""


class AsyncConnectionFeatures:
    """Members of AsyncConnection."""


class BaseCursorFeatures:
    """Members shared by Cursor and AsyncCursor."""


class CursorFeatures:
    """Members of Cursor."""


class AsyncCursorFeatures:
    """Members of AsyncCursor."""
