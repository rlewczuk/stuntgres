from __future__ import annotations

from ctypes import byref, c_void_p, string_at
from typing import Any

from .. import errors as e
from . import _ffi
from .misc import ConninfoOption, need_bytes


class Conninfo:
    """Read default connection options and parse connection strings."""

    @classmethod
    def get_defaults(cls) -> list[ConninfoOption]:
        """Return connection-option metadata and library default values."""
        lib = _ffi.get()
        opts = lib.PQconndefaults()
        if not opts:
            raise MemoryError("PQconndefaults failed")
        try:
            return cls._options_from_array(opts)
        finally:
            lib.PQconninfoFree(opts)

    @classmethod
    def parse(cls, conninfo: bytes) -> list[ConninfoOption]:
        """Parse a keyword string or URI, leaving unspecified values unset."""
        need_bytes(conninfo)
        lib = _ffi.get()
        errmsg = c_void_p()
        opts = lib.PQconninfoParse(conninfo, byref(errmsg))
        if not opts:
            if not errmsg.value:
                raise MemoryError("PQconninfoParse failed")
            try:
                text = string_at(errmsg.value).decode("utf-8", "replace")
            finally:
                lib.PQfreemem(errmsg)
            raise e.OperationalError(text.rstrip("\n"))
        try:
            return cls._options_from_array(opts)
        finally:
            lib.PQconninfoFree(opts)

    @classmethod
    def _options_from_array(cls, opts: Any) -> list[ConninfoOption]:
        """Copy a borrowed native option array without releasing its storage."""
        options: list[ConninfoOption] = []
        index = 0
        while True:
            opt = opts[index]
            if not opt.keyword:
                break
            options.append(
                ConninfoOption(
                    opt.keyword,
                    opt.envvar,
                    opt.compiled,
                    opt.val,
                    opt.label,
                    opt.dispchar,
                    opt.dispsize,
                )
            )
            index += 1
        return options
