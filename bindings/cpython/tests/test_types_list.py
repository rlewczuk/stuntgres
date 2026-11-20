"""Tests of stuntgres/types/list.py; no database."""
from __future__ import annotations

import unittest
from decimal import Decimal
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from stuntgres._transformer import Transformer
from stuntgres.types import array, list as module, numeric, string
from tests.adapt_util import FakeConnection, FakePGconn


class Code(int):
    """A user type dumped as "char" (OID 18)."""


class CodeDumper(adapt.Dumper):
    """Code -> "char"."""

    oid = 18

    def dump(self, obj: Any) -> bytes:
        return bytes((obj,))


def make(encoding: str = "utf-8") -> Transformer:
    """A transformer with numeric, string, array and list adapters."""
    m = adapt.AdaptersMap()
    numeric.register_default_adapters(m)
    string.register_default_adapters(m)
    array.register_default_adapters(m)
    module.register_default_adapters(m)
    return Transformer(FakeConnection(FakePGconn({}, encoding), m))


def dump(value: Any, encoding: str = "utf-8") -> tuple[bytes | None, int]:
    """Dump one parameter; return (text, oid)."""
    values, oids = make(encoding).dump_sequence([value])
    return values[0], oids[0]


class ListDumperTest(unittest.TestCase):
    """Python lists as array parameters."""

    def test_integers(self) -> None:
        eq = self.assertEqual
        eq(dump([1, 2, 3]), (b'{"1","2","3"}', 1007))
        eq(dump([1, None, 3]), (b'{"1",NULL,"3"}', 1007))
        eq(dump([[1, 2], [3, 4]]), (b'{{"1","2"},{"3","4"}}', 1007))
        eq(dump([40000, 1]), (b'{"40000","1"}', 1007))
        eq(dump([1, 2**40]), (b'{"1","1099511627776"}', 1016))
        eq(dump([2**40, 1]), (b'{"1099511627776","1"}', 1016))
        eq(dump([1, 2**70]), (b'{"1","1180591620717411303424"}', 1231))
        eq(
            dump([2**70, 2**40, 1]),
            (b'{"1180591620717411303424","1099511627776","1"}', 1231),
        )
        eq(dump([Decimal("1.5"), 2]), (b'{"1.5","2"}', 1231))

    def test_empty_and_null_only(self) -> None:
        eq = self.assertEqual
        eq(dump([]), (b"{}", 0))
        eq(dump([None]), (b"{NULL}", 0))
        eq(dump([None, None]), (b"{NULL,NULL}", 0))
        eq(dump([[]]), (b"{{}}", 0))
        eq(dump([[None], [None]]), (b"{{NULL},{NULL}}", 0))

    def test_strings(self) -> None:
        eq = self.assertEqual
        value = [
            "a", "b c", "", "NULL", 'q"q', "b\\s", "{x}", "a,b", None,
            "\u0107\U0001F600",
        ]
        eq(
            dump(value),
            (
                b'{"a","b c","","NULL","q\\"q","b\\\\s","{x}","a,b",NULL,'
                b'"\xc4\x87\xf0\x9f\x98\x80"}',
                0,
            ),
        )
        eq(dump(["1", "2"]), (b'{"1","2"}', 0))
        eq(dump(["\u0105"], "iso8859-2"), (b'{"\xb1"}', 0))

    def test_other_element_types(self) -> None:
        eq = self.assertEqual
        eq(
            dump([1.5, None, float("nan"), float("inf")]),
            (b'{"1.5",NULL,"NaN","Infinity"}', 1022),
        )
        eq(
            dump([Decimal("1.50"), Decimal("NaN"), None]),
            (b'{"1.50","NaN",NULL}', 1231),
        )
        eq(dump([True, False, None]), (b'{"t","f",NULL}', 1000))
        eq(
            dump([b"\x00\xff", b"", b'a\\b"c', None]),
            (b'{"\\\\x00ff","\\\\x","\\\\x615c622263",NULL}', 1001),
        )
        eq(dump([bytearray(b"a"), b"b"]), (b'{"\\\\x61","\\\\x62"}', 1001))

    def test_mixed_types(self) -> None:
        with self.assertRaises(e.DataError) as caught:
            dump([1, "a"])
        self.assertEqual(
            str(caught.exception),
            "cannot dump a list whose elements have different types"
            " (type OIDs 0, 23)",
        )
        with self.assertRaises(e.DataError):
            dump([1, 1.5])
        with self.assertRaises(e.DataError):
            dump([[1], [True]])

    def test_element_type_without_array_type(self) -> None:
        tx = make()
        tx.adapters.register_dumper(Code, CodeDumper)
        self.assertEqual(tx.dump_sequence([[Code(120), None]]), ([b'{"x",NULL}'], [0]))
        array.register_array(18, 1002, tx.adapters)
        other = Transformer(tx.adapters)
        self.assertEqual(other.dump_sequence([[Code(120)]]), ([b'{"x"}'], [1002]))

    def test_tuple_is_not_a_list(self) -> None:
        with self.assertRaises(e.ProgrammingError) as caught:
            dump((1, 2))
        self.assertEqual(
            str(caught.exception), "cannot adapt type 'tuple' as a query parameter"
        )

    def test_dumper_without_transformer(self) -> None:
        m = make().adapters
        dumper = module.ListDumper(list, FakeConnection(adapters=m))
        self.assertEqual(dumper.dump([1, None]), b'{"1",NULL}')
        self.assertEqual(dumper.dump_typed([1]), (b'{"1"}', 1007))
        self.assertEqual(dumper.oid, 0)

    def test_registration(self) -> None:
        m = adapt.AdaptersMap()
        module.register_default_adapters(m)
        self.assertIs(m.get_dumper(list), module.ListDumper)
