"""COPY, named cursors, two-phase commit and cluster control: the composition.

Every family lives in modules of its own. This module copies the members of
their classes into the six feature classes, which are the first base of the
connection and cursor classes, and collects the names the families export;
the package module copies those names (stuntgres/__init__.py).
"""
from __future__ import annotations

from . import _conn_control, _conn_servercur, _conn_servercur_async, _conn_tpc
from . import _cur_copy, _cur_copy_async

_FAMILIES = (
    _cur_copy, _cur_copy_async, _conn_servercur, _conn_servercur_async,
    _conn_tpc, _conn_control,
)

__all__: list[str] = []

for _module in _FAMILIES:
    for _name in _module.EXPORTS:
        globals()[_name] = getattr(_module, _name)
        __all__.append(_name)


def _merge(target: type, *sources: type) -> None:
    """Copy the members of the family classes into a feature class."""
    for source in sources:
        for name, value in vars(source).items():
            if not name.startswith("__"):
                setattr(target, name, value)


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


_merge(BaseConnectionFeatures, _conn_tpc.TpcBaseMixin)
_merge(
    ConnectionFeatures,
    _conn_tpc.TpcMixin, _conn_control.ControlMixin, _conn_servercur.ServerCursorMixin,
)
_merge(
    AsyncConnectionFeatures,
    _conn_tpc.AsyncTpcMixin,
    _conn_control.AsyncControlMixin,
    _conn_servercur_async.AsyncServerCursorMixin,
)
_merge(CursorFeatures, _cur_copy.CopyCursorMixin)
_merge(AsyncCursorFeatures, _cur_copy_async.AsyncCopyCursorMixin)
