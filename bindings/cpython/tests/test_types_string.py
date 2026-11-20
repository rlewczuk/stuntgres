"""Tests of stuntgres/types/string.py; no database."""
from __future__ import annotations

import unittest
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from stuntgres._transformer import Transformer
from stuntgres.types import string
from tests.adapt_util import FakeConnection, FakePGconn

ALL_BYTES = bytes(range(256))
ESCAPED_ALL = (
    b"".join(b"\\%03o" % n for n in range(32))
    + b" !\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\\\]^_`"
    + b"abcdefghijklmnopqrstuvwxyz{|}~"
    + b"".join(b"\\%03o" % n for n in range(127, 256))
)


def make(encoding: str = "utf-8") -> Transformer:
    """A transformer with the adapters of the module and a client encoding."""
    m = adapt.AdaptersMap()
    string.register_default_adapters(m)
    return Transformer(FakeConnection(FakePGconn({}, encoding), m))


def dump(value: Any, encoding: str = "utf-8") -> tuple[bytes | None, int]:
    """Dump one parameter; return (text, oid)."""
    values, oids = make(encoding).dump_sequence([value])
    return values[0], oids[0]


def load(oid: int, data: bytes, encoding: str = "utf-8") -> Any:
    """Load one value of the type with this OID."""
    return make(encoding).get_loader(oid).load(data)


class StringTest(unittest.TestCase):
    """str parameters and the text types."""

    def test_dump_str(self) -> None:
        eq = self.assertEqual
        eq(dump("abc"), (b"abc", 0))
        eq(dump(""), (b"", 0))
        eq(dump("it's \"q\" \\ back"), (b"it's \"q\" \\ back", 0))
        eq(dump("\u0107 \U0001F600"), (b"\xc4\x87 \xf0\x9f\x98\x80", 0))
        eq(dump("\u0105\u0107", "iso8859-2"), (b"\xb1\xe6", 0))

    def test_dump_str_errors(self) -> None:
        with self.assertRaises(e.DataError) as caught:
            dump("a\x00b")
        self.assertEqual(
            str(caught.exception),
            "PostgreSQL text cannot contain NUL (0x00) characters",
        )
        with self.assertRaises(UnicodeEncodeError):
            dump("\U0001F600", "iso8859-2")

    def test_str_text_dumper(self) -> None:
        m = adapt.AdaptersMap()
        string.register_default_adapters(m)
        m.register_dumper(str, string.StrTextDumper)
        self.assertEqual(Transformer(m).dump_sequence(["a"]), ([b"a"], [25]))

    def test_load_text(self) -> None:
        eq = self.assertEqual
        for oid in (25, 1043, 19, 705, 0, 600, 869):
            eq(load(oid, b"abc"), "abc")
        eq(load(25, b""), "")
        eq(load(25, b"line1\nline2\ttab"), "line1\nline2\ttab")
        eq(load(25, b"\xf0\x9f\x98\x80 \xc4\x87"), "\U0001F600 \u0107")
        eq(load(1042, b"ab   "), "ab   ")
        eq(load(25, b"\xb1\xe6", "iso8859-2"), "\u0105\u0107")
        with self.assertRaises(UnicodeDecodeError):
            load(25, b"\xff")


class ByteaTest(unittest.TestCase):
    """bytes-like parameters and both output formats of bytea."""

    def test_dump(self) -> None:
        eq = self.assertEqual
        eq(dump(b"\x00\xff"), (b"\\x00ff", 17))
        eq(dump(b""), (b"\\x", 17))
        eq(dump(bytearray(b"ab\\c'd")), (b"\\x61625c632764", 17))
        eq(dump(memoryview(b"\x01\x02")), (b"\\x0102", 17))
        eq(dump(ALL_BYTES), (b"\\x" + ALL_BYTES.hex().encode(), 17))

    def test_load_hex(self) -> None:
        eq = self.assertEqual
        eq(load(17, b"\\x"), b"")
        eq(load(17, b"\\x00ff"), b"\x00\xff")
        eq(load(17, b"\\xdeadbeef"), b"\xde\xad\xbe\xef")
        eq(load(17, b"\\x" + ALL_BYTES.hex().encode()), ALL_BYTES)
        self.assertIs(type(load(17, b"\\x00")), bytes)

    def test_load_escape(self) -> None:
        eq = self.assertEqual
        eq(load(17, b""), b"")
        eq(load(17, b"abc"), b"abc")
        eq(load(17, b"x"), b"x")
        eq(load(17, b"\\000\\377"), b"\x00\xff")
        eq(load(17, b"\\000\\001\\177\\200\\377\\\\'"), b"\x00\x01\x7f\x80\xff\\'")
        eq(load(17, b"\\\\\\\\"), b"\\\\")
        eq(load(17, b"\\\\x"), b"\\x")
        eq(load(17, ESCAPED_ALL), ALL_BYTES)

    def test_registration(self) -> None:
        m = adapt.AdaptersMap()
        string.register_default_adapters(m)
        same = self.assertIs
        same(m.get_dumper(str), string.StrDumper)
        for cls in (bytes, bytearray, memoryview):
            same(m.get_dumper(cls), string.BytesDumper)
        for oid in (0, 25, 1043, 1042, 19, 705):
            same(m.get_loader(oid), string.TextLoader)
        same(m.get_loader(17), string.ByteaLoader)
