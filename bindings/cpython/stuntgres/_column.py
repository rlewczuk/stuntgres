"""The column objects of Cursor.description."""
from __future__ import annotations

from typing import TYPE_CHECKING, Any, Sequence, overload

if TYPE_CHECKING:
    from .pq import PGresult

_BPCHAR, _VARCHAR, _BIT, _VARBIT = 1042, 1043, 1560, 1562
_NUMERIC, _INTERVAL = 1700, 1186
_TIMES = (1083, 1266, 1114, 1184)


class Column(Sequence[Any]):
    """One column of a result: a PEP 249 seven-item sequence with attributes."""

    __module__ = "stuntgres"

    def __init__(self, result: PGresult, index: int, encoding: str = "utf-8") -> None:
        name = result.fname(index)
        self._name = name.decode(encoding) if name else f"column_{index + 1}"
        self._ftype = result.ftype(index)
        self._fmod = result.fmod(index)
        self._fsize = result.fsize(index)

    def _items(self) -> tuple[Any, ...]:
        return (
            self.name, self.type_code, self.display_size, self.internal_size,
            self.precision, self.scale, self.null_ok,
        )

    def __len__(self) -> int:
        return 7

    @overload
    def __getitem__(self, index: int) -> Any: ...

    @overload
    def __getitem__(self, index: slice) -> tuple[Any, ...]: ...

    def __getitem__(self, index: int | slice) -> Any:
        return self._items()[index]

    def __repr__(self) -> str:
        return f"<Column {self._name!r}, type OID {self._ftype}>"

    @property
    def name(self) -> str:
        """The name of the column."""
        return self._name

    @property
    def type_code(self) -> int:
        """The OID of the column's type."""
        return self._ftype

    @property
    def display_size(self) -> int | None:
        """The declared length of char(n), varchar(n), bit(n) and varbit(n)."""
        if self._ftype in (_BPCHAR, _VARCHAR) and self._fmod >= 4:
            return self._fmod - 4
        if self._ftype in (_BIT, _VARBIT) and self._fmod >= 0:
            return self._fmod
        return None

    @property
    def internal_size(self) -> int | None:
        """The size in bytes of a fixed-size type, None for a variable one."""
        return self._fsize if self._fsize > 0 else None

    @property
    def precision(self) -> int | None:
        """Digits of numeric(p, s); fractional second digits of the time types."""
        if self._ftype == _NUMERIC and self._fmod >= 4:
            return ((self._fmod - 4) >> 16) & 0xFFFF
        if self._ftype in _TIMES and self._fmod >= 0:
            return self._fmod & 0xFFFF
        if self._ftype == _INTERVAL and self._fmod >= 0:
            digits = self._fmod & 0xFFFF
            return None if digits == 0xFFFF else digits
        return None

    @property
    def scale(self) -> int | None:
        """The scale of numeric(p, s); may be negative."""
        if self._ftype == _NUMERIC and self._fmod >= 4:
            return (((self._fmod - 4) & 0x7FF) ^ 0x400) - 0x400
        return None

    @property
    def null_ok(self) -> None:
        """Always None: a result does not tell whether a column is nullable."""
        return None
