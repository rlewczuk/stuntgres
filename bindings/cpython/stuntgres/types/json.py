"""Adapters of json and jsonb, and the wrappers that mark values as JSON."""
from __future__ import annotations

import json
from typing import Any, Callable, Union

from .. import _oids
from ..adapt import AdaptContext, AdaptersMap, Dumper, Loader
from ..adapt import _loader_encoding, context_adapters, context_encoding

JsonDumps = Callable[[Any], Union[str, bytes]]
JsonLoads = Callable[[str], Any]


class Json:
    """Mark a Python object to be sent as a json value."""

    __slots__ = ("obj", "dumps")

    def __init__(self, obj: Any, dumps: JsonDumps | None = None) -> None:
        self.obj = obj
        self.dumps = dumps

    def __repr__(self) -> str:
        return f"{type(self).__name__}({self.obj!r})"


class Jsonb(Json):
    """Mark a Python object to be sent as a jsonb value."""

    __slots__ = ()


class JsonDumper(Dumper):
    """Json -> json."""

    oid = _oids.JSON_OID
    _dumps: JsonDumps = staticmethod(json.dumps)

    def __init__(self, cls: type, context: AdaptContext | None = None) -> None:
        super().__init__(cls, context)
        self._encoding = context_encoding(context)

    def dump(self, obj: Any) -> bytes:
        """Serialize the wrapped object with its own or the registered function."""
        dumps = obj.dumps or self._dumps
        data = dumps(obj.obj)
        if isinstance(data, str):
            return data.encode(self._encoding)
        return bytes(data)


class JsonbDumper(JsonDumper):
    """Jsonb -> jsonb."""

    oid = _oids.JSONB_OID


class JsonLoader(Loader):
    """json -> the object json.loads makes."""

    _loads: JsonLoads = staticmethod(json.loads)

    def __init__(self, oid: int, context: AdaptContext | None = None) -> None:
        super().__init__(oid, context)
        self._encoding = _loader_encoding(context)

    def load(self, data: bytes) -> Any:
        """Parse the JSON text."""
        return self._loads(data.decode(self._encoding))


class JsonbLoader(JsonLoader):
    """jsonb -> the object json.loads makes."""


def set_json_dumps(dumps: JsonDumps, context: AdaptContext | None = None) -> None:
    """Set the function that serializes Json and Jsonb values in a context."""
    adapters = context_adapters(context)
    for wrapper, base in ((Json, JsonDumper), (Jsonb, JsonbDumper)):
        custom = type(base.__name__, (base,), {"_dumps": staticmethod(dumps)})
        adapters.register_dumper(wrapper, custom)


def set_json_loads(loads: JsonLoads, context: AdaptContext | None = None) -> None:
    """Set the function that parses json and jsonb values in a context."""
    adapters = context_adapters(context)
    for oid, base in ((_oids.JSON_OID, JsonLoader), (_oids.JSONB_OID, JsonbLoader)):
        custom = type(base.__name__, (base,), {"_loads": staticmethod(loads)})
        adapters.register_loader(oid, custom)


def register_default_adapters(adapters: AdaptersMap) -> None:
    """Register the adapters of this module in a map."""
    adapters.register_dumper(Json, JsonDumper)
    adapters.register_dumper(Jsonb, JsonbDumper)
    adapters.register_loader(_oids.JSON_OID, JsonLoader)
    adapters.register_loader(_oids.JSONB_OID, JsonbLoader)
