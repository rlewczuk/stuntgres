from __future__ import annotations

from ctypes import (
    CFUNCTYPE, POINTER, Structure, c_char_p, c_int, c_int64, c_size_t,
    c_uint, c_void_p,
)
import threading
from typing import Any, Callable, NamedTuple

from .. import errors as e
from . import _loader

P = c_void_p
S = c_char_p
I = c_int
U = c_uint
Z = c_size_t


class PGnotify_struct(Structure):
    """Represent the native notification layout, including its private link."""

    _fields_ = [("relname", S), ("be_pid", I), ("extra", S), ("next", P)]


class PQconninfoOption_struct(Structure):
    """Represent one native connection-option array entry."""

    _fields_ = [
        ("keyword", S), ("envvar", S), ("compiled", S), ("val", S),
        ("label", S), ("dispchar", S), ("dispsize", I),
    ]


OPTS = POINTER(PQconninfoOption_struct)
NoticeReceiver = CFUNCTYPE(None, P, P)
REQUIRED, OPTIONAL = True, False
RELEASED, HELD = "released", "held"


class Decl(NamedTuple):
    """Describe one libpq-spelled function and its ctypes calling contract."""

    name: str
    restype: Any
    argtypes: tuple[Any, ...]
    required: bool = REQUIRED
    gil: str = RELEASED


DECLARATIONS: tuple[Decl, ...] = (
    # Connect.
    Decl("PQconnectdb", P, (S,)),
    Decl("PQconnectStart", P, (S,)),
    Decl("PQconnectPoll", I, (P,)),
    Decl("PQfinish", None, (P,)),
    Decl("PQreset", None, (P,)),
    Decl("PQping", I, (S,)),
    # Conninfo.
    Decl("PQconninfoParse", OPTS, (S, POINTER(P))),
    Decl("PQconndefaults", OPTS, ()),
    Decl("PQconninfo", OPTS, (P,)),
    Decl("PQconninfoFree", None, (OPTS,)),
    # Status.
    Decl("PQstatus", I, (P,)),
    Decl("PQtransactionStatus", I, (P,)),
    Decl("PQerrorMessage", S, (P,)),
    Decl("PQdb", S, (P,)),
    Decl("PQuser", S, (P,)),
    Decl("PQpass", S, (P,)),
    Decl("PQhost", S, (P,)),
    Decl("PQport", S, (P,)),
    Decl("PQoptions", S, (P,)),
    Decl("PQparameterStatus", S, (P, S)),
    Decl("PQprotocolVersion", I, (P,)),
    Decl("PQserverVersion", I, (P,)),
    Decl("PQbackendPID", I, (P,)),
    Decl("PQsocket", I, (P,)),
    Decl("PQlibVersion", I, ()),
    # Nonblocking execution.
    Decl("PQsendQuery", I, (P, S)),
    Decl("PQsendQueryParams", I,
         (P, S, I, POINTER(U), POINTER(S), POINTER(I), POINTER(I), I)),
    Decl("PQsendPrepare", I, (P, S, S, I, POINTER(U))),
    Decl("PQsendQueryPrepared", I,
         (P, S, I, POINTER(S), POINTER(I), POINTER(I), I)),
    Decl("PQsendDescribePrepared", I, (P, S)),
    Decl("PQsendDescribePortal", I, (P, S)),
    Decl("PQsendClosePrepared", I, (P, S), OPTIONAL),
    Decl("PQsendClosePortal", I, (P, S), OPTIONAL),
    Decl("PQgetResult", P, (P,)),
    Decl("PQconsumeInput", I, (P,)),
    Decl("PQisBusy", I, (P,)),
    Decl("PQflush", I, (P,)),
    Decl("PQsetnonblocking", I, (P, I)),
    Decl("PQisnonblocking", I, (P,)),
    Decl("PQsocketPoll", I, (I, I, I, c_int64), OPTIONAL),
    Decl("PQgetCurrentTimeUSec", c_int64, (), OPTIONAL),
    # Row-by-row retrieval.
    Decl("PQsetSingleRowMode", I, (P,)),
    Decl("PQsetChunkedRowsMode", I, (P, I), OPTIONAL),
    # Blocking execution.
    Decl("PQexec", P, (P, S)),
    Decl("PQexecParams", P,
         (P, S, I, POINTER(U), POINTER(S), POINTER(I), POINTER(I), I)),
    Decl("PQprepare", P, (P, S, S, I, POINTER(U))),
    Decl("PQexecPrepared", P,
         (P, S, I, POINTER(S), POINTER(I), POINTER(I), I)),
    Decl("PQdescribePrepared", P, (P, S)),
    Decl("PQdescribePortal", P, (P, S)),
    Decl("PQclosePrepared", P, (P, S), OPTIONAL),
    Decl("PQclosePortal", P, (P, S), OPTIONAL),
    # Results.
    Decl("PQresultStatus", I, (P,), gil=HELD),
    Decl("PQntuples", I, (P,), gil=HELD),
    Decl("PQnfields", I, (P,), gil=HELD),
    Decl("PQbinaryTuples", I, (P,), gil=HELD),
    Decl("PQfname", S, (P, I), gil=HELD),
    Decl("PQftable", U, (P, I), gil=HELD),
    Decl("PQftablecol", I, (P, I), gil=HELD),
    Decl("PQfformat", I, (P, I), gil=HELD),
    Decl("PQftype", U, (P, I), gil=HELD),
    Decl("PQfsize", I, (P, I), gil=HELD),
    Decl("PQfmod", I, (P, I), gil=HELD),
    Decl("PQgetvalue", P, (P, I, I), gil=HELD),
    Decl("PQgetlength", I, (P, I, I), gil=HELD),
    Decl("PQgetisnull", I, (P, I, I), gil=HELD),
    Decl("PQnparams", I, (P,), gil=HELD),
    Decl("PQparamtype", U, (P, I), gil=HELD),
    Decl("PQcmdStatus", S, (P,), gil=HELD),
    Decl("PQcmdTuples", S, (P,), gil=HELD),
    Decl("PQoidValue", U, (P,), gil=HELD),
    Decl("PQclear", None, (P,)),
    Decl("PQfreemem", None, (P,)),
    # Errors and notices.
    Decl("PQresultErrorMessage", S, (P,), gil=HELD),
    Decl("PQresultErrorField", S, (P, I), gil=HELD),
    Decl("PQsetNoticeReceiver", P, (P, NoticeReceiver, P)),
    # Escaping.
    Decl("PQescapeLiteral", P, (P, S, Z)),
    Decl("PQescapeIdentifier", P, (P, S, Z)),
    Decl("PQescapeStringConn", Z, (P, S, S, Z, POINTER(I))),
    Decl("PQescapeString", Z, (S, S, Z)),
    Decl("PQescapeByteaConn", P, (P, S, Z, POINTER(Z))),
    Decl("PQescapeBytea", P, (S, Z, POINTER(Z))),
    Decl("PQunescapeBytea", P, (S, POINTER(Z))),
    # Cancel.
    Decl("PQgetCancel", P, (P,)),
    Decl("PQcancel", I, (P, S, I)),
    Decl("PQfreeCancel", None, (P,)),
    # COPY.
    Decl("PQputCopyData", I, (P, S, I)),
    Decl("PQputCopyEnd", I, (P, S)),
    Decl("PQgetCopyData", I, (P, POINTER(P), I)),
    # Notifications.
    Decl("PQnotifies", POINTER(PGnotify_struct), (P,)),
    # Extensions.
    Decl("PQXversion", S, (), OPTIONAL),
    Decl("PQXclusterDrop", I, (S, S, S, I), OPTIONAL),
    Decl("PQXreset", I, (P,), OPTIONAL),
    Decl("PQXdump", I, (P, POINTER(P), POINTER(Z)), OPTIONAL),
    Decl("PQXrestore", I, (P, S, Z), OPTIONAL),
)


def symbol_name(name: str, flavor: str) -> str:
    """Translate a libpq function name into the loaded library's spelling."""
    if flavor == "libpq":
        return name
    return ("S" if name[0].isupper() else "s") + name


def _missing(symbol: str) -> Callable[..., Any]:
    def missing(*args: Any) -> Any:
        raise e.NotSupportedError(
            f"{symbol} is not available in the loaded library"
        )

    return missing


class Library:
    """Bind the selected ABI to the loader's shared CDLL and PyDLL handles."""

    path: str
    flavor: str
    pid: int

    def __init__(self, loaded: _loader.Loaded) -> None:
        """Bind all declarations, rejecting missing required native symbols."""
        self.path = loaded.path
        self.flavor = loaded.flavor
        self.pid = loaded.pid
        self._present: set[str] = set()
        for decl in DECLARATIONS:
            dll = loaded.pydll if decl.gil == HELD else loaded.cdll
            symbol = symbol_name(decl.name, loaded.flavor)
            try:
                func = getattr(dll, symbol)
            except AttributeError:
                if decl.required:
                    raise e.InterfaceError(
                        f"{loaded.path!r} lacks the required function {symbol}"
                    ) from None
                setattr(self, decl.name, _missing(symbol))
                continue
            func.restype = decl.restype
            func.argtypes = list(decl.argtypes)
            setattr(self, decl.name, func)
            self._present.add(decl.name)

    def has(self, name: str) -> bool:
        """Return whether the libpq-spelled function was found in native code."""
        return name in self._present


_lock = threading.Lock()
_library: Library | None = None


def get() -> Library:
    """Return the lazy singleton, checking loader process identity on reuse."""
    global _library

    lib = _library
    if lib is not None:
        _loader.load()
        return lib
    with _lock:
        lib = _library
        if lib is None:
            lib = Library(_loader.load())
            _library = lib
        return lib
