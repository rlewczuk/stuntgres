"""Row factories: what a cursor returns for each row."""
from __future__ import annotations

import functools
from collections import namedtuple
from typing import Any, Callable, Protocol

RowMaker = Callable[[tuple[Any, ...]], Any]


class HasDescription(Protocol):
    """What a row factory reads of a cursor."""

    @property
    def description(self) -> Any: ...


RowFactory = Callable[[Any], RowMaker]


def _names(cursor: HasDescription) -> tuple[str, ...]:
    description = cursor.description
    if description is None:
        return ()
    return tuple(column.name for column in description)


def tuple_row(cursor: HasDescription) -> RowMaker:
    """Row factory: each row is a tuple of the column values (the default)."""
    return tuple


def dict_row(cursor: HasDescription) -> RowMaker:
    """Row factory: each row is a dict from column name to value.

    When two columns have the same name the last one wins.
    """
    names = _names(cursor)

    def make(values: tuple[Any, ...]) -> dict[str, Any]:
        return dict(zip(names, values))

    return make


@functools.lru_cache(maxsize=512)
def _row_class(names: tuple[str, ...]) -> Any:
    return namedtuple("Row", names, rename=True)  # type: ignore[misc]


def namedtuple_row(cursor: HasDescription) -> RowMaker:
    """Row factory: each row is a named tuple with the column names as fields.

    A name that is no Python identifier, a keyword or a repetition is replaced
    by its position: _0, _1, ... (collections.namedtuple with rename=True).
    """
    maker: RowMaker = _row_class(_names(cursor))._make
    return maker
