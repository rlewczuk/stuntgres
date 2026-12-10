"""Adaptation framework: dumpers, loaders and the map that registers them."""
from __future__ import annotations

import threading
from typing import TYPE_CHECKING, Any, NamedTuple, Protocol, runtime_checkable

from . import errors as e
from .pq import ConnStatus

if TYPE_CHECKING:
    from .pq import PGconn

TEXT = 0
BINARY = 1


class _ResultSettings(NamedTuple):
    """Owned decoding settings shared by all results of one execution."""

    encoding: str
    date_style: bytes | None
    interval_style: bytes | None
    time_zone: bytes | None


@runtime_checkable
class _SettingsContext(Protocol):
    """Internal protocol for contexts that retain captured result settings."""

    @property
    def result_settings(self) -> _ResultSettings | None:
        """Return captured result settings, or None when none are active."""
        ...


class AdaptContext(Protocol):
    """What gives adaptation its configuration: a map, a connection or a cursor."""

    @property
    def adapters(self) -> AdaptersMap:
        """The map dumpers and loaders are looked up in."""
        ...

    @property
    def connection(self) -> Any:
        """An object whose attribute `pgconn` is a pq.PGconn, or None."""
        ...


class Dumper:
    """Convert Python objects of one class into the text PostgreSQL reads."""

    format: int = TEXT
    oid: int = 0

    def __init__(self, cls: type, context: AdaptContext | None = None) -> None:
        self.cls = cls
        self.context = context

    def dump(self, obj: Any) -> bytes:
        """Return the value as PostgreSQL input text in the client encoding."""
        raise NotImplementedError

    def dump_typed(self, obj: Any) -> tuple[bytes, int]:
        """Return the dumped value and the OID to declare for it (0: unknown)."""
        return self.dump(obj), self.oid


class Loader:
    """Convert the text PostgreSQL sends for one type into a Python object."""

    format: int = TEXT

    def __init__(self, oid: int, context: AdaptContext | None = None) -> None:
        self.oid = oid
        self.context = context

    def load(self, data: bytes) -> Any:
        """Return the Python object for a non-NULL value."""
        raise NotImplementedError


class AdaptersMap:
    """Dumpers by Python class and loaders by type OID, with inheritance."""

    def __init__(self, template: AdaptersMap | None = None) -> None:
        self._lock = threading.Lock()
        self._dumpers: dict[tuple[type, int], type[Dumper]] = {}
        self._loaders: dict[tuple[int, int], type[Loader]] = {}
        self._array_oids: dict[int, int] = {}
        if template is not None:
            self._dumpers = template._dumpers
            self._loaders = template._loaders
            self._array_oids = template._array_oids

    @property
    def adapters(self) -> AdaptersMap:
        """The map itself, so that a map can be used as a context."""
        return self

    @property
    def connection(self) -> None:
        """A map has no connection."""
        return None

    def register_dumper(self, cls: type, dumper: type[Dumper]) -> None:
        """Use `dumper` for objects of class `cls` and of its subclasses."""
        if not isinstance(cls, type):
            raise TypeError(f"a class expected, got {cls!r}")
        with self._lock:
            changed = dict(self._dumpers)
            changed[cls, dumper.format] = dumper
            self._dumpers = changed

    def register_loader(self, oid: int, loader: type[Loader]) -> None:
        """Use `loader` for values of the type with this OID (0: the fallback)."""
        if not isinstance(oid, int):
            raise TypeError(f"an OID (int) expected, got {oid!r}")
        with self._lock:
            changed = dict(self._loaders)
            changed[oid, loader.format] = loader
            self._loaders = changed

    def register_array_oid(self, oid: int, array_oid: int) -> None:
        """Record the OID of the array type whose elements have type `oid`."""
        with self._lock:
            changed = dict(self._array_oids)
            changed[oid] = array_oid
            self._array_oids = changed

    def get_dumper(self, cls: type, format: int = TEXT) -> type[Dumper]:
        """Return the dumper class for `cls`, looking along its MRO."""
        dumpers = self._dumpers
        for base in cls.__mro__:
            found = dumpers.get((base, format))
            if found is not None:
                return found
        raise e.ProgrammingError(
            f"cannot adapt type {cls.__qualname__!r} as a query parameter"
        )

    def get_loader(self, oid: int, format: int = TEXT) -> type[Loader] | None:
        """Return the loader class registered for an OID, or None."""
        return self._loaders.get((oid, format))

    def get_array_oid(self, oid: int) -> int:
        """Return the OID of the array type of an element type, or 0."""
        return self._array_oids.get(oid, 0)


def context_adapters(context: AdaptContext | None) -> AdaptersMap:
    """Return the map of a context; the global map when there is none."""
    if context is not None:
        return context.adapters
    from . import _defaults

    return _defaults.adapters


def context_pgconn(context: AdaptContext | None) -> PGconn | None:
    """Return the open pq connection behind a context, or None."""
    if context is None:
        return None
    connection = context.connection
    if connection is None:
        return None
    pgconn: PGconn | None = connection.pgconn
    if pgconn is None or pgconn.status != ConnStatus.OK:
        return None
    return pgconn


def context_encoding(context: AdaptContext | None) -> str:
    """Return the Python codec of the connection's client encoding."""
    pgconn = context_pgconn(context)
    return pgconn.encoding if pgconn is not None else "utf-8"


def context_parameter(context: AdaptContext | None, name: bytes) -> bytes | None:
    """Return a parameter status of the connection, None when unknown."""
    pgconn = context_pgconn(context)
    return pgconn.parameter_status(name) if pgconn is not None else None


def _result_settings(context: AdaptContext | None) -> _ResultSettings | None:
    """Return captured result settings when `context` exposes them."""
    if isinstance(context, _SettingsContext):
        return context.result_settings
    return None


def _loader_encoding(context: AdaptContext | None) -> str:
    """Use retained result settings; standalone contexts keep live defaults."""
    settings = _result_settings(context)
    if settings is not None:
        return settings.encoding
    return context_encoding(context)


def _loader_parameter(context: AdaptContext | None, name: bytes) -> bytes | None:
    """Read captured loader settings, including None, without touching PGconn."""
    settings = _result_settings(context)
    if settings is None:
        # Standalone adaptation retains the public helper's live behavior.
        return context_parameter(context, name)
    if name == b"DateStyle":
        return settings.date_style
    if name == b"IntervalStyle":
        return settings.interval_style
    if name == b"TimeZone":
        return settings.time_zone
    return None
