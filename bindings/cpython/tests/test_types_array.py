"""Tests of stuntgres/types/array.py; no database."""
from __future__ import annotations

import unittest
from decimal import Decimal
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from stuntgres._transformer import Transformer
from stuntgres.types import array, numeric, string
from stuntgres.types.array import parse_array
from tests.adapt_util import FakeConnection, FakePGconn

# The text of experiment 1 for a text[] with every character that needs quotes.
QUOTED = (
    '{a,"","NULL","null","nuLL","a b"," a","a ","a,b","a\\"b","a\\\\b","{}","a{b",'
    '"x}y","new\nline","tab\t","cr\r","vt\x0b","ff\x0c",NULL,\u0107,\U0001F600,a;b,'
    "a'b,a=b,[1],\" \"}"
)
QUOTED_ITEMS = [
    "a", "", "NULL", "null", "nuLL", "a b", " a", "a ", "a,b", 'a"b', "a\\b", "{}",
    "a{b", "x}y", "new\nline", "tab\t", "cr\r", "vt\x0b", "ff\x0c", None, "\u0107",
    "\U0001F600", "a;b", "a'b", "a=b", "[1]", " ",
]


def make(encoding: str = "utf-8") -> Transformer:
    """A transformer with numeric, string and array adapters."""
    m = adapt.AdaptersMap()
    numeric.register_default_adapters(m)
    string.register_default_adapters(m)
    array.register_default_adapters(m)
    return Transformer(FakeConnection(FakePGconn({}, encoding), m))


def load(oid: int, data: bytes, encoding: str = "utf-8") -> Any:
    """Load one array value of the array type with this OID."""
    return make(encoding).get_loader(oid).load(data)


class ParseArrayTest(unittest.TestCase):
    """The array text parser."""

    def test_flat(self) -> None:
        eq = self.assertEqual
        eq(parse_array("{}"), [])
        eq(parse_array("{1,2,3}"), ["1", "2", "3"])
        eq(parse_array("{1,NULL,3}"), ["1", None, "3"])
        eq(parse_array("{NULL}"), [None])
        eq(parse_array('{""}'), [""])
        eq(parse_array('{"NULL"}'), ["NULL"])
        eq(parse_array("{nul,nulls}"), ["nul", "nulls"])
        eq(parse_array("{t,f,NULL}"), ["t", "f", None])

    def test_quoting(self) -> None:
        eq = self.assertEqual
        eq(parse_array(QUOTED), QUOTED_ITEMS)
        eq(parse_array('{"a\\"b"}'), ['a"b'])
        eq(parse_array('{"a\\\\b"}'), ["a\\b"])
        eq(parse_array('{"{"}'), ["{"])
        eq(parse_array('{"}"}'), ["}"])
        eq(parse_array('{"\n"}'), ["\n"])
        eq(parse_array('{"\\\\x00ff","\\\\x"}'), ["\\x00ff", "\\x"])
        eq(
            parse_array('{"{\\"a\\": 1}","[1,2]","null",NULL}'),
            ['{"a": 1}', "[1,2]", "null", None],
        )
        eq(
            parse_array('{"2000-01-01 12:34:56",infinity}'),
            ["2000-01-01 12:34:56", "infinity"],
        )
        eq(parse_array('{"a  ","b c"}'), ["a  ", "b c"])

    def test_nested(self) -> None:
        eq = self.assertEqual
        eq(parse_array("{{1,2},{3,4}}"), [["1", "2"], ["3", "4"]])
        eq(parse_array("{{{1},{2}},{{3},{4}}}"), [[["1"], ["2"]], [["3"], ["4"]]])
        eq(parse_array("{{1,NULL},{NULL,4}}"), [["1", None], [None, "4"]])
        eq(parse_array("{{a,b},{c,NULL}}"), [["a", "b"], ["c", None]])

    def test_lower_bounds_are_dropped(self) -> None:
        eq = self.assertEqual
        eq(parse_array("[2:4]={1,2,3}"), ["1", "2", "3"])
        eq(parse_array("[-1:0]={1,2}"), ["1", "2"])
        eq(parse_array("[0:1][2:3]={{1,2},{3,4}}"), [["1", "2"], ["3", "4"]])
        eq(parse_array("[2:2][1:1]={{5}}"), [["5"]])

    def test_delimiter(self) -> None:
        eq = self.assertEqual
        eq(
            parse_array("{(1,1),(0,0);(3,3),(2,2)}", ";"),
            ["(1,1),(0,0)", "(3,3),(2,2)"],
        )
        eq(parse_array("{a;b}"), ["a;b"])
        eq(parse_array("{a;b}", ";"), ["a", "b"])

    def test_convert(self) -> None:
        eq = self.assertEqual
        eq(parse_array("{1,NULL,3}", ",", int), [1, None, 3])
        eq(parse_array("{{1},{2}}", convert=int), [[1], [2]])
        eq(parse_array('{"1"}', convert=int), [1])

    def test_malformed(self) -> None:
        bad = ("", "1,2", "{1,2", "{1,2}}", "{1}{2}", "[1:2]{1,2}", '{"a}', "{}x", ",")
        for text in bad:
            with self.assertRaises(e.DataError) as caught:
                parse_array(text)
            self.assertEqual(
                str(caught.exception), f"malformed array value: {text!r}"
            )
        with self.assertRaises(e.DataError) as caught:
            parse_array("{" + "x" * 100)
        self.assertEqual(
            str(caught.exception), "malformed array value: " + repr("{" + "x" * 59)
        )


class ArrayLoaderTest(unittest.TestCase):
    """Array loaders over the element loaders."""

    def test_core_arrays(self) -> None:
        eq = self.assertEqual
        eq(load(1007, b"{}"), [])
        eq(load(1007, b"{1,2,3}"), [1, 2, 3])
        eq(load(1007, b"{{1,2},{3,4}}"), [[1, 2], [3, 4]])
        eq(load(1007, b"{1,NULL,3}"), [1, None, 3])
        eq(load(1007, b"[2:4]={1,2,3}"), [1, 2, 3])
        eq(load(1005, b"{1,2}"), [1, 2])
        eq(load(1016, b"{1,2}"), [1, 2])
        eq(load(1028, b"{1,2}"), [1, 2])
        eq(load(1000, b"{t,f,NULL}"), [True, False, None])
        eq(load(1022, b"{1.5,Infinity,-Infinity}"), [1.5, float("inf"), float("-inf")])
        eq(load(1021, b"{1.5}"), [1.5])
        eq(
            load(1231, b"{1.50,Infinity,NULL}"),
            [Decimal("1.50"), Decimal("Infinity"), None],
        )
        eq(load(1009, QUOTED.encode()), QUOTED_ITEMS)
        eq(load(1009, b"{{a,b},{c,NULL}}"), [["a", "b"], ["c", None]])
        eq(load(1015, b'{a,"b c"}'), ["a", "b c"])
        eq(load(1014, b'{"a  ","b c"}'), ["a  ", "b c"])
        eq(load(1003, b'{a,"b c"}'), ["a", "b c"])
        eq(load(1001, b'{"\\\\x00ff","\\\\x"}'), [b"\x00\xff", b""])
        eq(load(1001, b'{"\\\\000\\\\377\\\\\\\\",""}'), [b"\x00\xff\\", b""])

    def test_client_encoding(self) -> None:
        self.assertEqual(
            load(1009, b'{\xb1,"\xe6 x"}', "iso8859-2"),
            ["\u0105", "\u0107 x"],
        )

    def test_register_array(self) -> None:
        conn = FakeConnection(adapters=adapt.AdaptersMap())
        string.register_default_adapters(conn.adapters)
        self.assertIsNone(array.register_array(600, 1017, conn))
        array.register_array(603, 1020, conn, ";")
        tx = Transformer(conn)
        self.assertEqual(
            tx.get_loader(1017).load(b'{"(1,2)","(3,4)"}'),
            ["(1,2)", "(3,4)"],
        )
        self.assertEqual(
            tx.get_loader(1020).load(b"{(1,1),(0,0);(3,3),(2,2)}"),
            ["(1,1),(0,0)", "(3,3),(2,2)"],
        )
        cls = conn.adapters.get_loader(1020)
        self.assertTrue(issubclass(cls, array.ArrayLoader))
        self.assertEqual(
            (cls.__name__, cls.base_oid, cls.delimiter),
            ("ArrayLoader_1020", 603, ";"),
        )
        self.assertEqual(conn.adapters.get_array_oid(600), 1017)
        self.assertEqual(adapt.context_adapters(None).get_array_oid(600), 0)

    def test_no_element_loader(self) -> None:
        m = adapt.AdaptersMap()
        array.register_array(23, 1007, m)
        with self.assertRaises(e.InterfaceError) as caught:
            Transformer(m).get_loader(1007)
        self.assertEqual(
            str(caught.exception),
            "no loader for the array element type with OID 23",
        )

    def test_registration(self) -> None:
        m = adapt.AdaptersMap()
        array.register_default_adapters(m)
        pairs = {
            16: 1000, 17: 1001, 19: 1003, 20: 1016, 21: 1005, 23: 1007, 25: 1009,
            26: 1028, 114: 199, 700: 1021, 701: 1022, 1042: 1014, 1043: 1015,
            1082: 1182, 1083: 1183, 1114: 1115, 1184: 1185, 1186: 1187, 1266: 1270,
            1700: 1231, 2950: 2951, 3802: 3807,
        }
        for oid, array_oid in pairs.items():
            cls = m.get_loader(array_oid)
            self.assertTrue(issubclass(cls, array.ArrayLoader))
            self.assertEqual((cls.base_oid, cls.delimiter), (oid, ","))
            self.assertEqual(m.get_array_oid(oid), array_oid)
        self.assertIsNone(m.get_loader(23))
