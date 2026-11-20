"""The base class of Connection and AsyncConnection."""
from __future__ import annotations

from ._conn_cancel import CancelMixin
from ._conn_core import ConnCore, IsolationLevel, Notify
from ._conn_exec import ExecMixin
from ._conn_notices import NoticesMixin
from ._conn_notify import NotifyMixin
from ._conn_txnopts import TxnOptionsMixin
from ._features import BaseConnectionFeatures

__all__ = ["BaseConnection", "ConnCore", "IsolationLevel", "Notify"]


class BaseConnection(
    BaseConnectionFeatures,
    CancelMixin,
    NotifyMixin,
    NoticesMixin,
    TxnOptionsMixin,
    ExecMixin,
):
    """All state and every generator of a connection; no waiting, no lock."""
