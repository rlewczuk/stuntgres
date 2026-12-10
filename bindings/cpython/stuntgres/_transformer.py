"""The object that dumps the parameters and loads the rows of one cursor."""
from __future__ import annotations

from typing import TYPE_CHECKING, Any, Callable, Sequence

from . import errors as e
from .adapt import TEXT, AdaptContext, AdaptersMap, Dumper, Loader
from .adapt import _ResultSettings, context_adapters, context_encoding, context_parameter

if TYPE_CHECKING:
    from .pq import PGresult

RowMaker = Callable[[tuple[Any, ...]], Any]


class Transformer:
    """Dump parameter sequences and load result rows with cached adapters."""

    def __init__(self, context: AdaptContext | None = None) -> None:
        self._adapters = context_adapters(context)
        self._connection = context.connection if context is not None else None
        self.encoding = context_encoding(context)
        self._result_settings: _ResultSettings | None = None
        self._dumpers: dict[tuple[type, int], Dumper] = {}
        self._pgresult: PGresult | None = None
        self._row_loaders: list[Callable[[bytes], Any]] = []

    @classmethod
    def from_context(cls, context: AdaptContext | None) -> Transformer:
        """Return `context` when it is a Transformer, else a new one for it."""
        if isinstance(context, Transformer):
            return context
        return cls(context)

    @property
    def adapters(self) -> AdaptersMap:
        """The map this transformer looks adapters up in."""
        return self._adapters

    @property
    def connection(self) -> Any:
        """The connection of the context, or None."""
        return self._connection

    @property
    def pgresult(self) -> PGresult | None:
        """The result whose rows `load_rows` converts."""
        return self._pgresult

    @property
    def result_settings(self) -> _ResultSettings | None:
        """Captured row-decoding settings for the active result, or None."""
        return self._result_settings

    def get_dumper(self, cls: type, format: int = TEXT) -> Dumper:
        """Return the dumper instance for a class; one instance per class."""
        key = (cls, format)
        dumper = self._dumpers.get(key)
        if dumper is None:
            dumper = self._adapters.get_dumper(cls, format)(cls, self)
            self._dumpers[key] = dumper
        return dumper

    def dump_sequence(
        self, params: Sequence[Any]
    ) -> tuple[list[bytes | None], list[int]]:
        """Dump the parameters of one statement into values and OIDs."""
        values: list[bytes | None] = []
        oids: list[int] = []
        dumpers = self._dumpers
        for param in params:
            if param is None:
                values.append(None)
                oids.append(0)
                continue
            dumper = dumpers.get((type(param), TEXT))
            if dumper is None:
                dumper = self.get_dumper(type(param))
            data, oid = dumper.dump_typed(param)
            values.append(data)
            oids.append(oid)
        return values, oids

    def get_loader(self, oid: int, format: int = TEXT) -> Loader:
        """Return a new loader for a type OID; unknown types use the fallback."""
        cls = self._adapters.get_loader(oid, format)
        if cls is None:
            cls = self._adapters.get_loader(0, format)
            if cls is None:
                raise e.InterfaceError(
                    f"no loader for the type with OID {oid} and no fallback loader"
                )
        return cls(oid, self)

    def _capture_result_settings(self, results: Sequence[PGresult]) -> None:
        """Capture row-decoding settings under the caller's execution lock."""
        self._result_settings = None
        if not any(result.nfields for result in results):
            return
        settings = _ResultSettings(
            context_encoding(self),
            context_parameter(self, b"DateStyle"),
            context_parameter(self, b"IntervalStyle"),
            context_parameter(self, b"TimeZone"),
        )
        self.encoding = settings.encoding
        self._result_settings = settings

    def set_pgresult(self, result: PGresult | None) -> None:
        """Choose one loader per column of `result`; None forgets the result."""
        self._pgresult = result
        if result is None:
            self._row_loaders = []
            return
        self._set_loaders(
            [(result.ftype(i), result.fformat(i)) for i in range(result.nfields)]
        )

    def set_loader_types(self, oids: Sequence[int], format: int = TEXT) -> None:
        """Choose the loaders of `load_sequence` from a list of type OIDs."""
        self._set_loaders([(oid, format) for oid in oids])

    def _set_loaders(self, columns: list[tuple[int, int]]) -> None:
        made: dict[tuple[int, int], Callable[[bytes], Any]] = {}
        loaders = []
        for column in columns:
            load = made.get(column)
            if load is None:
                load = made[column] = self.get_loader(*column).load
            loaders.append(load)
        self._row_loaders = loaders

    def load_rows(
        self, first: int, last: int, make_row: RowMaker | None = None
    ) -> list[Any]:
        """Convert rows first..last-1 of the result into tuples (or rows)."""
        if self._pgresult is None:
            raise e.InterfaceError("no result to load rows from")
        loaders = self._row_loaders
        rows: list[Any] = []
        for record in self._pgresult.get_rows(first, last):
            row = tuple(
                [
                    None if value is None else load(value)
                    for load, value in zip(loaders, record)
                ]
            )
            rows.append(row if make_row is None else make_row(row))
        return rows

    def load_row(self, row: int, make_row: RowMaker | None = None) -> Any:
        """Convert one row of the result; None when the row does not exist."""
        rows = self.load_rows(row, row + 1, make_row)
        return rows[0] if rows else None

    def load_sequence(self, record: Sequence[bytes | None]) -> tuple[Any, ...]:
        """Convert one record of values with the loaders that were set."""
        loaders = self._row_loaders
        if len(record) != len(loaders):
            raise e.InterfaceError(
                f"cannot load a record of {len(record)} values"
                f" with {len(loaders)} loaders"
            )
        return tuple(
            [
                None if value is None else load(value)
                for load, value in zip(loaders, record)
            ]
        )
