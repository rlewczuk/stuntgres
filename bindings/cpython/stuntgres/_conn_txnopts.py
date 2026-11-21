"""Characteristics of the transactions a connection begins."""
from __future__ import annotations

from ._conn_core import ConnCore, IsolationLevel

_LEVELS = {
    IsolationLevel.READ_UNCOMMITTED: b"READ UNCOMMITTED",
    IsolationLevel.READ_COMMITTED: b"READ COMMITTED",
    IsolationLevel.REPEATABLE_READ: b"REPEATABLE READ",
    IsolationLevel.SERIALIZABLE: b"SERIALIZABLE",
}


class TxnOptionsMixin(ConnCore):
    """isolation_level, read_only and deferrable, and the BEGIN they give."""

    @property
    def isolation_level(self) -> IsolationLevel | None:
        """Isolation level of new transactions; None: the session default."""
        return self._isolation_level

    @isolation_level.setter
    def isolation_level(self, value: IsolationLevel | None) -> None:
        self._assign("isolation_level", value)

    @property
    def read_only(self) -> bool | None:
        """Whether new transactions are read-only; None: the session default."""
        return self._read_only

    @read_only.setter
    def read_only(self, value: bool | None) -> None:
        self._assign("read_only", value)

    @property
    def deferrable(self) -> bool | None:
        """Whether new transactions are deferrable; None: the session default."""
        return self._deferrable

    @deferrable.setter
    def deferrable(self, value: bool | None) -> None:
        self._assign("deferrable", value)

    def _set_isolation_level(self, value: IsolationLevel | None) -> None:
        self._check_intrans("isolation_level")
        self._isolation_level = None if value is None else IsolationLevel(value)

    def _set_read_only(self, value: bool | None) -> None:
        self._check_intrans("read_only")
        self._read_only = None if value is None else bool(value)

    def _set_deferrable(self, value: bool | None) -> None:
        self._check_intrans("deferrable")
        self._deferrable = None if value is None else bool(value)

    def _begin_statement(self) -> bytes:
        """BEGIN with the options the three attributes ask for."""
        parts = [b"BEGIN"]
        if self._isolation_level is not None:
            parts.append(b"ISOLATION LEVEL " + _LEVELS[self._isolation_level])
        if self._read_only is not None:
            parts.append(b"READ ONLY" if self._read_only else b"READ WRITE")
        if self._deferrable is not None:
            parts.append(b"DEFERRABLE" if self._deferrable else b"NOT DEFERRABLE")
        return b" ".join(parts)
