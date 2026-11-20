from __future__ import annotations

import ctypes
import os
from pathlib import Path
import subprocess
import sys
from types import SimpleNamespace
import unittest
from unittest import mock

from stuntgres import errors
from stuntgres.pq import _ffi, _loader


_OPTIONAL = {
    "PQsendClosePrepared", "PQsendClosePortal", "PQsocketPoll",
    "PQgetCurrentTimeUSec", "PQsetChunkedRowsMode", "PQclosePrepared",
    "PQclosePortal", "PQXversion", "PQXclusterDrop", "PQXreset", "PQXdump",
    "PQXrestore",
}
_HELD = {
    "PQresultStatus", "PQntuples", "PQnfields", "PQbinaryTuples", "PQfname",
    "PQftable", "PQftablecol", "PQfformat", "PQftype", "PQfsize", "PQfmod",
    "PQgetvalue", "PQgetlength", "PQgetisnull", "PQnparams", "PQparamtype",
    "PQcmdStatus", "PQcmdTuples", "PQoidValue", "PQresultErrorMessage",
    "PQresultErrorField",
}


class _FakeDLL:
    def __init__(self, symbols: set[str], tag: str) -> None:
        self.symbols = symbols
        self.tag = tag

    def __getattr__(self, name: str) -> SimpleNamespace:
        if name not in self.symbols:
            raise AttributeError(name)
        return SimpleNamespace(symbol=name, dll=self.tag)


def _loaded(flavor: str = "libspq", missing: set[str] | None = None) -> _loader.Loaded:
    symbols = {_ffi.symbol_name(d.name, flavor) for d in _ffi.DECLARATIONS}
    symbols -= missing or set()
    return _loader.Loaded(
        _FakeDLL(symbols, "cdll"), _FakeDLL(symbols, "pydll"),
        "/fake/lib.so", flavor, os.getpid(),
    )


class FfiTest(unittest.TestCase):
    """Pin the declaration ABI and lazy binder without loading native code."""

    def test_table_shape(self) -> None:
        """The exact inventory, metadata and declaration defaults remain stable."""
        rows = _ffi.DECLARATIONS
        self.assertIsInstance(rows, tuple)
        self.assertEqual(len(rows), 94)
        self.assertEqual(len({d.name for d in rows}), 94)
        self.assertEqual(sum(d.required for d in rows), 82)
        self.assertEqual({d.name for d in rows if not d.required}, _OPTIONAL)
        self.assertEqual({d.name for d in rows if d.gil == "held"}, _HELD)
        self.assertEqual(
            _ffi.Decl._fields, ("name", "restype", "argtypes", "required", "gil")
        )
        self.assertEqual(_ffi.Decl("sample", None, ()),
                         ("sample", None, (), True, "released"))
        self.assertIs(_ffi.REQUIRED, True)
        self.assertIs(_ffi.OPTIONAL, False)
        self.assertEqual((_ffi.RELEASED, _ffi.HELD), ("released", "held"))
        for row in rows:
            with self.subTest(name=row.name):
                self.assertIsInstance(row, _ffi.Decl)
                self.assertIsInstance(row.argtypes, tuple)
                self.assertIs(row.required, row.name not in _OPTIONAL)
                self.assertEqual(row.gil, "held" if row.name in _HELD else "released")

    def test_rows(self) -> None:
        """All ordered row signatures match the independent design literals."""
        P, S, I = ctypes.c_void_p, ctypes.c_char_p, ctypes.c_int
        U, Z, T = ctypes.c_uint, ctypes.c_size_t, ctypes.c_int64
        PP, PS, PI = ctypes.POINTER(P), ctypes.POINTER(S), ctypes.POINTER(I)
        PU, PZ = ctypes.POINTER(U), ctypes.POINTER(Z)
        opts = ctypes.POINTER(_ffi.PQconninfoOption_struct)
        notice = ctypes.POINTER(_ffi.PGnotify_struct)
        receiver = _ffi.NoticeReceiver
        expected = (
            ("PQconnectdb", P, (S,)),
            ("PQconnectStart", P, (S,)),
            ("PQconnectPoll", I, (P,)),
            ("PQfinish", None, (P,)),
            ("PQreset", None, (P,)),
            ("PQping", I, (S,)),
            ("PQconninfoParse", opts, (S, PP)),
            ("PQconndefaults", opts, ()),
            ("PQconninfo", opts, (P,)),
            ("PQconninfoFree", None, (opts,)),
            ("PQstatus", I, (P,)),
            ("PQtransactionStatus", I, (P,)),
            ("PQerrorMessage", S, (P,)),
            ("PQdb", S, (P,)),
            ("PQuser", S, (P,)),
            ("PQpass", S, (P,)),
            ("PQhost", S, (P,)),
            ("PQport", S, (P,)),
            ("PQoptions", S, (P,)),
            ("PQparameterStatus", S, (P, S)),
            ("PQprotocolVersion", I, (P,)),
            ("PQserverVersion", I, (P,)),
            ("PQbackendPID", I, (P,)),
            ("PQsocket", I, (P,)),
            ("PQlibVersion", I, ()),
            ("PQsendQuery", I, (P, S)),
            ("PQsendQueryParams", I, (P, S, I, PU, PS, PI, PI, I)),
            ("PQsendPrepare", I, (P, S, S, I, PU)),
            ("PQsendQueryPrepared", I, (P, S, I, PS, PI, PI, I)),
            ("PQsendDescribePrepared", I, (P, S)),
            ("PQsendDescribePortal", I, (P, S)),
            ("PQsendClosePrepared", I, (P, S)),
            ("PQsendClosePortal", I, (P, S)),
            ("PQgetResult", P, (P,)),
            ("PQconsumeInput", I, (P,)),
            ("PQisBusy", I, (P,)),
            ("PQflush", I, (P,)),
            ("PQsetnonblocking", I, (P, I)),
            ("PQisnonblocking", I, (P,)),
            ("PQsocketPoll", I, (I, I, I, T)),
            ("PQgetCurrentTimeUSec", T, ()),
            ("PQsetSingleRowMode", I, (P,)),
            ("PQsetChunkedRowsMode", I, (P, I)),
            ("PQexec", P, (P, S)),
            ("PQexecParams", P, (P, S, I, PU, PS, PI, PI, I)),
            ("PQprepare", P, (P, S, S, I, PU)),
            ("PQexecPrepared", P, (P, S, I, PS, PI, PI, I)),
            ("PQdescribePrepared", P, (P, S)),
            ("PQdescribePortal", P, (P, S)),
            ("PQclosePrepared", P, (P, S)),
            ("PQclosePortal", P, (P, S)),
            ("PQresultStatus", I, (P,)),
            ("PQntuples", I, (P,)),
            ("PQnfields", I, (P,)),
            ("PQbinaryTuples", I, (P,)),
            ("PQfname", S, (P, I)),
            ("PQftable", U, (P, I)),
            ("PQftablecol", I, (P, I)),
            ("PQfformat", I, (P, I)),
            ("PQftype", U, (P, I)),
            ("PQfsize", I, (P, I)),
            ("PQfmod", I, (P, I)),
            ("PQgetvalue", P, (P, I, I)),
            ("PQgetlength", I, (P, I, I)),
            ("PQgetisnull", I, (P, I, I)),
            ("PQnparams", I, (P,)),
            ("PQparamtype", U, (P, I)),
            ("PQcmdStatus", S, (P,)),
            ("PQcmdTuples", S, (P,)),
            ("PQoidValue", U, (P,)),
            ("PQclear", None, (P,)),
            ("PQfreemem", None, (P,)),
            ("PQresultErrorMessage", S, (P,)),
            ("PQresultErrorField", S, (P, I)),
            ("PQsetNoticeReceiver", P, (P, receiver, P)),
            ("PQescapeLiteral", P, (P, S, Z)),
            ("PQescapeIdentifier", P, (P, S, Z)),
            ("PQescapeStringConn", Z, (P, S, S, Z, PI)),
            ("PQescapeString", Z, (S, S, Z)),
            ("PQescapeByteaConn", P, (P, S, Z, PZ)),
            ("PQescapeBytea", P, (S, Z, PZ)),
            ("PQunescapeBytea", P, (S, PZ)),
            ("PQgetCancel", P, (P,)),
            ("PQcancel", I, (P, S, I)),
            ("PQfreeCancel", None, (P,)),
            ("PQputCopyData", I, (P, S, I)),
            ("PQputCopyEnd", I, (P, S)),
            ("PQgetCopyData", I, (P, PP, I)),
            ("PQnotifies", notice, (P,)),
            ("PQXversion", S, ()),
            ("PQXclusterDrop", I, (S, S, S, I)),
            ("PQXreset", I, (P,)),
            ("PQXdump", I, (P, PP, PZ)),
            ("PQXrestore", I, (P, S, Z)),
        )
        self.assertEqual(len(_ffi.DECLARATIONS), len(expected))
        for actual, (name, restype, argtypes) in zip(_ffi.DECLARATIONS, expected):
            with self.subTest(name=name):
                self.assertEqual(actual.name, name)
                self.assertIs(actual.restype, restype)
                self.assertEqual(actual.argtypes, argtypes)
        for alias, ctype in (("P", P), ("S", S), ("I", I), ("U", U), ("Z", Z),
                             ("OPTS", opts)):
            self.assertIs(getattr(_ffi, alias), ctype)

    def test_symbol_name(self) -> None:
        """Native spelling follows flavor and initial-letter case only."""
        for name, flavor, expected in (
            ("PQexec", "libspq", "SPQexec"),
            ("PQXreset", "libspq", "SPQXreset"),
            ("pg_encoding_to_char", "libspq", "spg_encoding_to_char"),
            ("PQexec", "libpq", "PQexec"),
        ):
            with self.subTest(name=name, flavor=flavor):
                self.assertEqual(_ffi.symbol_name(name, flavor), expected)

    def test_bind_libspq(self) -> None:
        """Every symbol receives its signature and the intended GIL handle."""
        lib = _ffi.Library(_loaded())
        self.assertEqual(lib.PQexec.symbol, "SPQexec")
        self.assertEqual(lib.PQexec.dll, "cdll")
        self.assertIs(lib.PQexec.restype, ctypes.c_void_p)
        self.assertEqual(lib.PQexec.argtypes, [ctypes.c_void_p, ctypes.c_char_p])
        self.assertEqual(lib.PQntuples.dll, "pydll")
        self.assertIs(lib.has("PQXreset"), True)
        self.assertEqual(lib.flavor, "libspq")
        self.assertEqual(lib.pid, os.getpid())
        self.assertEqual(lib.path, "/fake/lib.so")
        self.assertIs(lib.has("SPQexec"), False)
        self.assertIs(lib.has("not_a_function"), False)
        for row in _ffi.DECLARATIONS:
            with self.subTest(name=row.name):
                bound = getattr(lib, row.name)
                self.assertEqual(bound.symbol, "S" + row.name)
                self.assertEqual(bound.dll, "pydll" if row.name in _HELD else "cdll")
                self.assertIs(bound.restype, row.restype)
                self.assertIsInstance(bound.argtypes, list)
                self.assertEqual(bound.argtypes, list(row.argtypes))
                self.assertIs(lib.has(row.name), True)

    def test_bind_libpq_optional_missing(self) -> None:
        """Missing optional symbols bind callable failures without version probing."""
        missing = {"PQXversion", "PQXclusterDrop", "PQXreset", "PQXdump",
                   "PQXrestore", "PQsetChunkedRowsMode"}
        lib = _ffi.Library(_loaded("libpq", missing))
        self.assertIs(lib.has("PQXversion"), False)
        self.assertIs(lib.has("PQsetChunkedRowsMode"), False)
        self.assertIs(lib.has("PQexec"), True)
        for name, args, message in (
            ("PQXversion", (), "PQXversion is not available in the loaded library"),
            ("PQsetChunkedRowsMode", (1, 2),
             "PQsetChunkedRowsMode is not available in the loaded library"),
        ):
            with self.subTest(name=name):
                with self.assertRaises(errors.NotSupportedError) as caught:
                    getattr(lib, name)(*args)
                self.assertEqual(str(caught.exception), message)
        lib = _ffi.Library(_loaded("libpq", _OPTIONAL))
        for name in _OPTIONAL:
            with self.subTest(absent=name):
                self.assertIs(lib.has(name), False)
                self.assertTrue(callable(getattr(lib, name)))
                with self.assertRaises(errors.NotSupportedError) as caught:
                    getattr(lib, name)()
                self.assertEqual(str(caught.exception),
                                 name + " is not available in the loaded library")
        self.assertIs(lib.has("PQexec"), True)

    def test_required_missing(self) -> None:
        """Required-symbol failures identify the native name and suppress context."""
        with self.assertRaises(errors.InterfaceError) as caught:
            _ffi.Library(_loaded(missing={"SPQconnectdb"}))
        self.assertEqual(
            str(caught.exception),
            "'/fake/lib.so' lacks the required function SPQconnectdb",
        )
        self.assertTrue(caught.exception.__suppress_context__)
        self.assertIsNone(caught.exception.__cause__)

    def test_get(self) -> None:
        """The singleton checks forks and never caches a failed construction."""
        saved = _ffi._library
        self.addCleanup(setattr, _ffi, "_library", saved)
        _ffi._library = None
        loaded = _loaded()
        with mock.patch.object(_loader, "load", return_value=loaded) as load:
            first = _ffi.get()
            self.assertIs(_ffi.get(), first)
            self.assertEqual(load.call_count, 2)
        message = (
            "libspq cannot be used in a process forked after the library was loaded"
        )
        failure = errors.InterfaceError(message)
        with mock.patch.object(_loader, "load", side_effect=failure) as load:
            with self.assertRaises(errors.InterfaceError) as caught:
                _ffi.get()
            self.assertIs(caught.exception, failure)
            self.assertEqual(str(caught.exception), message)
            load.assert_called_once_with()
        self.assertIs(_ffi._library, first)
        _ffi._library = None
        broken = _loaded(missing={"SPQconnectdb"})
        with mock.patch.object(_loader, "load", side_effect=[broken, loaded]) as load:
            with self.assertRaises(errors.InterfaceError) as caught:
                _ffi.get()
            self.assertEqual(str(caught.exception),
                             "'/fake/lib.so' lacks the required function SPQconnectdb")
            self.assertIsNone(_ffi._library)
            recovered = _ffi.get()
            self.assertIsInstance(recovered, _ffi.Library)
            self.assertIs(_ffi._library, recovered)
            self.assertEqual(load.call_count, 2)

    def test_structures(self) -> None:
        """Structure fields and callback types preserve the supported 64-bit ABI."""
        S, I, P = ctypes.c_char_p, ctypes.c_int, ctypes.c_void_p
        self.assertEqual([f[0] for f in _ffi.PGnotify_struct._fields_],
                         ["relname", "be_pid", "extra", "next"])
        self.assertEqual(_ffi.PGnotify_struct._fields_,
                         [("relname", S), ("be_pid", I), ("extra", S), ("next", P)])
        self.assertEqual(_ffi.PQconninfoOption_struct._fields_, [
            ("keyword", S), ("envvar", S), ("compiled", S), ("val", S),
            ("label", S), ("dispchar", S), ("dispsize", I),
        ])
        self.assertEqual(ctypes.sizeof(_ffi.PGnotify_struct), 32)
        self.assertEqual(ctypes.sizeof(_ffi.PQconninfoOption_struct), 56)
        self.assertIs(_ffi.NoticeReceiver._restype_, None)
        self.assertEqual(_ffi.NoticeReceiver._argtypes_, (P, P))

    def test_import_loads_nothing(self) -> None:
        """A bounded fresh import leaves the native loader untouched."""
        package = Path(__file__).resolve().parents[1]
        environment = dict(os.environ, PYTHONPATH=str(package))
        result = subprocess.run(
            [sys.executable, "-c",
             "import stuntgres.pq._ffi, stuntgres.pq._loader as l; "
             "print(l.loaded_pid())"],
            cwd=package,
            env=environment,
            capture_output=True,
            text=True,
            timeout=10,
            check=False,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, "None\n")
        self.assertEqual(result.stderr, "")
