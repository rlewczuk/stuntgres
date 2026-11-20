"""Tests of stuntgres/types/numeric.py; no database."""
from __future__ import annotations

import enum
import math
import unittest
from decimal import Decimal
from typing import Any

from stuntgres import adapt
from stuntgres._transformer import Transformer
from stuntgres.types import numeric


class Color(enum.IntEnum):
    """An int subclass."""

    RED = 7


def make() -> Transformer:
    """A transformer whose map holds only the adapters of the module."""
    m = adapt.AdaptersMap()
    numeric.register_default_adapters(m)
    return Transformer(m)


def dump(value: Any) -> tuple[bytes | None, int]:
    """Dump one parameter; return (text, oid)."""
    values, oids = make().dump_sequence([value])
    return values[0], oids[0]


def load(oid: int, data: bytes) -> Any:
    """Load one value of the type with this OID."""
    return make().get_loader(oid).load(data)


class NumericDumpTest(unittest.TestCase):
    """bool, int, float and Decimal as parameters."""

    def test_bool(self) -> None:
        self.assertEqual(dump(True), (b"t", 16))
        self.assertEqual(dump(False), (b"f", 16))

    def test_int_by_magnitude(self) -> None:
        eq = self.assertEqual
        eq(dump(0), (b"0", 23))
        eq(dump(1), (b"1", 23))
        eq(dump(-1), (b"-1", 23))
        eq(dump(32768), (b"32768", 23))
        eq(dump(2**31 - 1), (b"2147483647", 23))
        eq(dump(-(2**31)), (b"-2147483648", 23))
        eq(dump(2**31), (b"2147483648", 20))
        eq(dump(-(2**31) - 1), (b"-2147483649", 20))
        eq(dump(2**63 - 1), (b"9223372036854775807", 20))
        eq(dump(-(2**63)), (b"-9223372036854775808", 20))
        eq(dump(2**63), (b"9223372036854775808", 1700))
        eq(dump(-(2**63) - 1), (b"-9223372036854775809", 1700))
        eq(dump(2**70), (b"1180591620717411303424", 1700))

    def test_int_subclass(self) -> None:
        self.assertEqual(dump(Color.RED), (b"7", 23))
        tx = make()
        self.assertEqual(tx.get_dumper(int).dump(5), b"5")
        self.assertEqual(tx.get_dumper(int).oid, 23)

    def test_float(self) -> None:
        eq = self.assertEqual
        eq(dump(1.5), (b"1.5", 701))
        eq(dump(0.0), (b"0.0", 701))
        eq(dump(-0.0), (b"-0.0", 701))
        eq(dump(0.1), (b"0.1", 701))
        eq(dump(1e16), (b"1e+16", 701))
        eq(dump(1e-5), (b"1e-05", 701))
        eq(dump(1e300), (b"1e+300", 701))
        eq(dump(5e-324), (b"5e-324", 701))
        eq(dump(1.7976931348623157e308), (b"1.7976931348623157e+308", 701))
        eq(dump(float("nan")), (b"NaN", 701))
        eq(dump(float("inf")), (b"Infinity", 701))
        eq(dump(float("-inf")), (b"-Infinity", 701))

    def test_decimal(self) -> None:
        eq = self.assertEqual
        eq(dump(Decimal("1.50")), (b"1.50", 1700))
        eq(
            dump(Decimal("12345678901234567890.123456789")),
            (b"12345678901234567890.123456789", 1700),
        )
        eq(dump(Decimal("-0")), (b"-0", 1700))
        eq(dump(Decimal("1E+2")), (b"1E+2", 1700))
        eq(dump(Decimal("0E-7")), (b"0E-7", 1700))
        eq(dump(Decimal("1E-30")), (b"1E-30", 1700))
        eq(dump(Decimal("NaN")), (b"NaN", 1700))
        eq(dump(Decimal("sNaN")), (b"NaN", 1700))
        eq(dump(Decimal("-NaN")), (b"NaN", 1700))
        eq(dump(Decimal("Infinity")), (b"Infinity", 1700))
        eq(dump(Decimal("-Infinity")), (b"-Infinity", 1700))


class NumericLoadTest(unittest.TestCase):
    """The text PostgreSQL 18.6 sends, loaded."""

    def test_bool(self) -> None:
        self.assertIs(load(16, b"t"), True)
        self.assertIs(load(16, b"f"), False)

    def test_integers(self) -> None:
        eq = self.assertEqual
        eq(load(21, b"-32768"), -32768)
        eq(load(21, b"32767"), 32767)
        eq(load(23, b"-2147483648"), -2147483648)
        eq(load(23, b"2147483647"), 2147483647)
        eq(load(20, b"-9223372036854775808"), -9223372036854775808)
        eq(load(20, b"9223372036854775807"), 9223372036854775807)
        eq(load(26, b"0"), 0)
        eq(load(26, b"4294967295"), 4294967295)
        self.assertIs(type(load(23, b"0")), int)

    def test_floats(self) -> None:
        eq = self.assertEqual
        eq(load(700, b"1.5"), 1.5)
        eq(load(700, b"3.4028235e+38"), 3.4028235e38)
        eq(load(700, b"1e-45"), 1e-45)
        eq(load(700, b"1.6777216e+07"), 16777216.0)
        eq(load(701, b"0"), 0.0)
        eq(load(701, b"1.7976931348623157e+308"), 1.7976931348623157e308)
        eq(load(701, b"5e-324"), 5e-324)
        eq(load(701, b"1e-05"), 1e-05)
        eq(load(701, b"0.3333333333333333"), 0.3333333333333333)
        eq(load(701, b"1.2345678901234568e+17"), 1.2345678901234568e17)
        eq(load(701, b"Infinity"), math.inf)
        eq(load(701, b"-Infinity"), -math.inf)
        self.assertTrue(math.isnan(load(701, b"NaN")))
        self.assertTrue(math.isnan(load(700, b"NaN")))
        self.assertEqual(math.copysign(1.0, load(701, b"-0")), -1.0)
        self.assertIs(type(load(701, b"0")), float)

    def test_numeric(self) -> None:
        eq = self.assertEqual
        for text in (
            "0", "0.0", "0.00", "1", "-1", "1.50", "-123.4500", "9007199254740993",
            "123456789012345678901234567890.123456789012345678901234567890",
            "0.00000000000000000001", "100000000000000000000", "Infinity", "-Infinity",
        ):
            value = load(1700, text.encode())
            self.assertIs(type(value), Decimal)
            eq(format(value, "f"), text)
        eq(load(1700, b"1.50").as_tuple().exponent, -2)
        self.assertTrue(load(1700, b"NaN").is_nan())
        eq(load(1700, b"12345678901234567890.123456789") % 1, Decimal("0.123456789"))

    def test_registration(self) -> None:
        m = adapt.AdaptersMap()
        numeric.register_default_adapters(m)
        eq = self.assertIs
        eq(m.get_dumper(bool), numeric.BoolDumper)
        eq(m.get_dumper(int), numeric.IntDumper)
        eq(m.get_dumper(float), numeric.FloatDumper)
        eq(m.get_dumper(Decimal), numeric.DecimalDumper)
        eq(m.get_loader(16), numeric.BoolLoader)
        for oid in (21, 23, 20, 26):
            eq(m.get_loader(oid), numeric.IntLoader)
        eq(m.get_loader(700), numeric.FloatLoader)
        eq(m.get_loader(701), numeric.FloatLoader)
        eq(m.get_loader(1700), numeric.NumericLoader)
        self.assertIsNone(m.get_loader(25))
