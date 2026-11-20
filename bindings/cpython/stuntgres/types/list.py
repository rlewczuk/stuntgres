"""Dumping of Python lists as PostgreSQL arrays."""
from __future__ import annotations

from typing import Any

from .. import _oids
from .. import errors as e
from .._transformer import Transformer
from ..adapt import AdaptContext, AdaptersMap, Dumper

_INTEGERS = (_oids.INT2_OID, _oids.INT4_OID, _oids.INT8_OID, _oids.NUMERIC_OID)


class ListDumper(Dumper):
    """list -> the array type of its elements; unknown when there is none."""

    oid = _oids.INVALID_OID

    def __init__(self, cls: type, context: AdaptContext | None = None) -> None:
        super().__init__(cls, context)
        self._tx = Transformer.from_context(context)

    def dump(self, obj: Any) -> bytes:
        """Return the array text; every element is quoted, None is NULL."""
        return self.dump_typed(obj)[0]

    def dump_typed(self, obj: Any) -> tuple[bytes, int]:
        """Return the array text and the OID of the array type."""
        out: list[str] = []
        oids: list[int] = []
        self._walk(obj, out, oids)
        text = "".join(out).encode(self._tx.encoding)
        if not oids:
            return text, _oids.INVALID_OID
        element = oids[0]
        if len(oids) > 1:
            if any(oid not in _INTEGERS for oid in oids):
                raise e.DataError(
                    "cannot dump a list whose elements have different types"
                    f" (type OIDs {', '.join(str(oid) for oid in sorted(oids))})"
                )
            element = max(oids, key=_INTEGERS.index)
        return text, self._tx.adapters.get_array_oid(element)

    def _walk(self, items: list[Any], out: list[str], oids: list[int]) -> None:
        tx = self._tx
        encoding = tx.encoding
        out.append("{")
        first = True
        for item in items:
            if first:
                first = False
            else:
                out.append(",")
            if item is None:
                out.append("NULL")
            elif isinstance(item, list):
                self._walk(item, out, oids)
            else:
                data, oid = tx.get_dumper(type(item)).dump_typed(item)
                if oid not in oids:
                    oids.append(oid)
                text = data.decode(encoding)
                if "\\" in text or '"' in text:
                    text = text.replace("\\", "\\\\").replace('"', '\\"')
                out.append('"' + text + '"')
        out.append("}")


def register_default_adapters(adapters: AdaptersMap) -> None:
    """Register the adapters of this module in a map."""
    adapters.register_dumper(list, ListDumper)
