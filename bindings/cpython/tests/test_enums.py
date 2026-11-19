from __future__ import annotations

import codecs
import os
from pathlib import Path
import subprocess
import sys
import textwrap
from types import SimpleNamespace
import unittest

from stuntgres import _encodings, _gentypes, errors, pq
from stuntgres.pq import _enums, misc

ROOT = Path(__file__).resolve().parents[1]


class EnumsTest(unittest.TestCase):
    """Cover literal protocol values and import-safe low-level helpers."""

    def test_values(self) -> None:
        """Match every public enum member to its native integer value."""
        expected = (
            (pq.ConnStatus, {
                "OK": 0, "BAD": 1, "STARTED": 2, "MADE": 3,
                "AWAITING_RESPONSE": 4, "AUTH_OK": 5, "SETENV": 6,
                "SSL_STARTUP": 7, "NEEDED": 8, "CHECK_WRITABLE": 9,
                "CONSUME": 10, "GSS_STARTUP": 11, "CHECK_TARGET": 12,
                "CHECK_STANDBY": 13, "ALLOCATED": 14, "AUTHENTICATING": 15,
            }),
            (pq.PollingStatus, {
                "FAILED": 0, "READING": 1, "WRITING": 2, "OK": 3, "ACTIVE": 4,
            }),
            (pq.ExecStatus, {
                "EMPTY_QUERY": 0, "COMMAND_OK": 1, "TUPLES_OK": 2,
                "COPY_OUT": 3, "COPY_IN": 4, "BAD_RESPONSE": 5,
                "NONFATAL_ERROR": 6, "FATAL_ERROR": 7, "COPY_BOTH": 8,
                "SINGLE_TUPLE": 9, "PIPELINE_SYNC": 10,
                "PIPELINE_ABORTED": 11, "TUPLES_CHUNK": 12,
            }),
            (pq.TransactionStatus, {
                "IDLE": 0, "ACTIVE": 1, "INTRANS": 2, "INERROR": 3, "UNKNOWN": 4,
            }),
            (pq.Ping, {
                "OK": 0, "REJECT": 1, "NO_RESPONSE": 2, "NO_ATTEMPT": 3,
            }),
            (pq.Format, {"TEXT": 0, "BINARY": 1}),
            (pq.DiagnosticField, {
                "SEVERITY": 83, "SEVERITY_NONLOCALIZED": 86, "SQLSTATE": 67,
                "MESSAGE_PRIMARY": 77, "MESSAGE_DETAIL": 68, "MESSAGE_HINT": 72,
                "STATEMENT_POSITION": 80, "INTERNAL_POSITION": 112,
                "INTERNAL_QUERY": 113, "CONTEXT": 87, "SCHEMA_NAME": 115,
                "TABLE_NAME": 116, "COLUMN_NAME": 99, "DATATYPE_NAME": 100,
                "CONSTRAINT_NAME": 110, "SOURCE_FILE": 70, "SOURCE_LINE": 76,
                "SOURCE_FUNCTION": 82,
            }),
        )
        for enum_type, members in expected:
            with self.subTest(enum=enum_type.__name__):
                self.assertEqual({m.name: m.value for m in enum_type}, members)

    def test_gentypes(self) -> None:
        """Match wait and readiness flags to the generator protocol."""
        Wait, Ready = _gentypes.Wait, _gentypes.Ready
        self.assertEqual((Wait.R, Wait.W, Wait.RW), (1, 2, 3))
        self.assertEqual((Ready.NONE, Ready.R, Ready.W, Ready.RW), (0, 1, 2, 3))
        self.assertEqual(Wait.RW & Ready.R, 1)

    def test_plain_data(self) -> None:
        """Preserve named-tuple fields and positional notification data."""
        notify = misc.PGnotify(b"ch", 7, b"x")
        self.assertEqual(notify.relname, b"ch")
        self.assertEqual(notify.be_pid, 7)
        self.assertEqual(notify.extra, b"x")
        self.assertEqual(tuple(notify), (b"ch", 7, b"x"))
        self.assertEqual(misc.ConninfoOption._fields, (
            "keyword", "envvar", "compiled", "val", "label", "dispchar", "dispsize",
        ))

    def test_need_bytes(self) -> None:
        """Accept bytes without conversion and reject other input types."""
        value = b"x"
        self.assertEqual(misc.need_bytes(value), b"x")
        self.assertIs(misc.need_bytes(value), value)
        for value, message in (
            ("x", "bytes expected, got str"),
            (bytearray(b"x"), "bytes expected, got bytearray"),
            (None, "bytes expected, got NoneType"),
        ):
            with self.subTest(value=value):
                with self.assertRaises(TypeError) as raised:
                    misc.need_bytes(value)
                self.assertEqual(str(raised.exception), message)

    def test_error_message(self) -> None:
        """Decode messages with replacement and strip trailing newlines."""
        for raw, expected in (
            (b"ERROR:  x\n", "ERROR:  x"),
            (b"", "no error details available"),
            (b"\xff\n", "\ufffd"),
        ):
            with self.subTest(raw=raw):
                self.assertEqual(
                    misc.error_message(SimpleNamespace(error_message=raw)), expected,
                )
        self.assertEqual(
            misc.error_message(SimpleNamespace(error_message=b"\xe9"), "latin1"),
            "\xe9",
        )

    def test_python_codec(self) -> None:
        """Normalize PostgreSQL names and report unsupported encodings."""
        for name, expected in (
            (b"UTF8", "utf-8"), (b"LATIN1", "iso8859-1"),
            (b"LATIN9", "iso8859-15"), (b"WIN1252", "cp1252"),
            (b"SJIS", "shift_jis"), (b"EUC_JP", "euc_jp"),
            (b"SQL_ASCII", "ascii"), (b"latin1", "iso8859-1"),
            (b"ISO_8859_5", "iso8859-5"),
        ):
            with self.subTest(name=name):
                self.assertEqual(_encodings.python_codec(name), expected)
        with self.assertRaises(errors.NotSupportedError) as raised:
            _encodings.python_codec(b"EUC_TW")
        self.assertEqual(
            str(raised.exception), "client encoding EUC_TW has no Python codec",
        )

    def test_codec_table(self) -> None:
        """Require forty codec entries supported by this interpreter."""
        self.assertEqual(len(_encodings._CODECS), 40)
        for value in _encodings._CODECS.values():
            with self.subTest(codec=value):
                codecs.lookup(value)

    def test_package(self) -> None:
        """Expose eager enum identities without resolving native classes."""
        self.assertEqual(pq.__impl__, "ctypes")
        self.assertIn("PGconn", pq.__all__)
        self.assertIs(pq.ExecStatus, _enums.ExecStatus)
        with self.assertRaises(AttributeError) as raised:
            getattr(pq, "nosuch")
        self.assertEqual(
            str(raised.exception),
            "module 'stuntgres.pq' has no attribute 'nosuch'",
        )

    def test_import_is_free_of_side_effects(self) -> None:
        """Import in a fresh process without threads or native libraries."""
        environment = os.environ.copy()
        previous = environment.get("PYTHONPATH")
        environment["PYTHONPATH"] = str(ROOT) + (
            os.pathsep + previous if previous else ""
        )
        code = textwrap.dedent("""\
            import stuntgres.pq
            import stuntgres._gentypes
            import stuntgres._encodings
            import threading

            with open("/proc/self/maps", encoding="utf-8") as stream:
                maps = stream.read()
            print(threading.active_count(), "libpq" in maps or "libspq" in maps)
        """)
        result = subprocess.run(
            [sys.executable, "-c", code],
            capture_output=True,
            text=True,
            timeout=60,
            env=environment,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, "1 False\n", result.stderr)
