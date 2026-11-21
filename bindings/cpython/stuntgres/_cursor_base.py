"""The base class of Cursor and AsyncCursor."""
from __future__ import annotations

from ._cur_fetch import FetchMixin
from ._cur_many import ManyMixin
from ._cur_nextset import NextsetMixin
from ._cur_optional import OptionalMixin
from ._features import BaseCursorFeatures

__all__ = ["BaseCursor"]


class BaseCursor(
    BaseCursorFeatures, OptionalMixin, NextsetMixin, ManyMixin, FetchMixin
):
    """All state and every generator of a cursor; no waiting, no lock."""
