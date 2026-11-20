"""Adapters of bool, the integer types, the float types and numeric."""
from __future__ import annotations

from decimal import Decimal
from typing import Any

from .. import _oids
from ..adapt import AdaptersMap, Dumper, Loader

_INT4_MIN, _INT4_MAX = -(2**31), 2**31 - 1
_INT8_MIN, _INT8_MAX = -(2**63), 2**63 - 1


class BoolDumper(Dumper):
    """bool -> bool."""

    oid = _oids.BOOL_OID

    def dump(self, obj: Any) -> bytes:
        """Return b"t" or b"f"."""
        return b"t" if obj else b"f"


class IntDumper(Dumper):
    """int -> int4, int8 or numeric: the type PostgreSQL gives the same literal."""

    oid = _oids.INT4_OID

    def dump(self, obj: Any) -> bytes:
        """Return the decimal digits."""
        return b"%d" % obj

    def dump_typed(self, obj: Any) -> tuple[bytes, int]:
        """Return the digits and the OID chosen by magnitude."""
        if _INT4_MIN <= obj <= _INT4_MAX:
            oid = _oids.INT4_OID
        elif _INT8_MIN <= obj <= _INT8_MAX:
            oid = _oids.INT8_OID
        else:
            oid = _oids.NUMERIC_OID
        return b"%d" % obj, oid


class FloatDumper(Dumper):
    """float -> float8."""

    oid = _oids.FLOAT8_OID

    def dump(self, obj: Any) -> bytes:
        """Return the shortest text that reads back as the same float8."""
        if obj != obj:
            return b"NaN"
        if obj == float("inf"):
            return b"Infinity"
        if obj == float("-inf"):
            return b"-Infinity"
        return float.__repr__(obj).encode("ascii")


class DecimalDumper(Dumper):
    """decimal.Decimal -> numeric."""

    oid = _oids.NUMERIC_OID

    def dump(self, obj: Any) -> bytes:
        """Return the exact text of the number; any NaN becomes NaN."""
        if obj.is_nan():
            return b"NaN"
        return str(obj).encode("ascii")


class BoolLoader(Loader):
    """bool -> bool."""

    def load(self, data: bytes) -> bool:
        """Return True for b"t"."""
        return data == b"t"


class IntLoader(Loader):
    """int2, int4, int8, oid -> int."""

    def load(self, data: bytes) -> int:
        """Return the integer."""
        return int(data)


class FloatLoader(Loader):
    """float4, float8 -> float."""

    def load(self, data: bytes) -> float:
        """Return the float; NaN, Infinity and -Infinity are understood."""
        return float(data)


class NumericLoader(Loader):
    """numeric -> decimal.Decimal."""

    def load(self, data: bytes) -> Decimal:
        """Return the exact number; NaN, Infinity and -Infinity are understood."""
        return Decimal(data.decode("ascii"))


def register_default_adapters(adapters: AdaptersMap) -> None:
    """Register the adapters of this module in a map."""
    adapters.register_dumper(bool, BoolDumper)
    adapters.register_dumper(int, IntDumper)
    adapters.register_dumper(float, FloatDumper)
    adapters.register_dumper(Decimal, DecimalDumper)
    adapters.register_loader(_oids.BOOL_OID, BoolLoader)
    for oid in (_oids.INT2_OID, _oids.INT4_OID, _oids.INT8_OID, _oids.OID_OID):
        adapters.register_loader(oid, IntLoader)
    adapters.register_loader(_oids.FLOAT4_OID, FloatLoader)
    adapters.register_loader(_oids.FLOAT8_OID, FloatLoader)
    adapters.register_loader(_oids.NUMERIC_OID, NumericLoader)
