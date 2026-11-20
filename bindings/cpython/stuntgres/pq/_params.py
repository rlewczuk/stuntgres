from __future__ import annotations

from ctypes import c_char_p, c_int, c_uint
from typing import Any, Sequence, Union

from .misc import need_bytes

Buffer = Union[bytes, bytearray, memoryview]


def values_arrays(
    param_values: Sequence[Buffer | None] | None, param_formats: Sequence[int] | None
) -> tuple[int, Any, Any, Any]:
    """Build value, explicit-length and optional format arrays for a native call."""
    n = len(param_values) if param_values else 0
    if param_formats is not None and len(param_formats) != n:
        raise ValueError(
            f"got {n} param_values but {len(param_formats)} param_formats"
        )
    if n == 0:
        return 0, None, None, None
    assert param_values is not None
    raw = [
        v if v is None or isinstance(v, bytes) else bytes(v) for v in param_values
    ]
    avalues = (c_char_p * n)(*raw)
    alengths = (c_int * n)(*[0 if v is None else len(v) for v in raw])
    aformats = (c_int * n)(*param_formats) if param_formats is not None else None
    return n, avalues, alengths, aformats


def types_array(param_types: Sequence[int] | None, count: int | None) -> Any:
    """Build unsigned OID storage, checking the supplied value count if present."""
    if param_types is None:
        return None
    if count is not None and len(param_types) != count:
        raise ValueError(
            f"got {count} param_values but {len(param_types)} param_types"
        )
    if not param_types:
        return None
    return (c_uint * len(param_types))(*param_types)


def query_params(
    command: bytes,
    param_values: Sequence[Buffer | None] | None,
    param_types: Sequence[int] | None,
    param_formats: Sequence[int] | None,
    result_format: int,
) -> tuple[Any, ...]:
    """Return the native parameterized-query arguments after the connection."""
    need_bytes(command)
    n, avalues, alengths, aformats = values_arrays(param_values, param_formats)
    atypes = types_array(param_types, n)
    return command, n, atypes, avalues, alengths, aformats, result_format


def prepare_params(
    name: bytes, command: bytes, param_types: Sequence[int] | None
) -> tuple[Any, ...]:
    """Return native prepare arguments while retaining the OID array."""
    need_bytes(name)
    need_bytes(command)
    atypes = types_array(param_types, None)
    return name, command, len(param_types) if param_types else 0, atypes


def prepared_params(
    name: bytes,
    param_values: Sequence[Buffer | None] | None,
    param_formats: Sequence[int] | None,
    result_format: int,
) -> tuple[Any, ...]:
    """Return native prepared-execution arguments retaining all value storage."""
    need_bytes(name)
    n, avalues, alengths, aformats = values_arrays(param_values, param_formats)
    return name, n, avalues, alengths, aformats, result_format
