"""Round trips of NULL, numbers, text and bytea, and placeholder cases."""
from __future__ import annotations

import math
from decimal import Decimal

from stuntgres import errors as e
from stuntgres.types.string import StrTextDumper
from tests.adapt_db import AdaptTestCase

ALL_BYTES = bytes(range(256))
UNTYPED = "42P18: could not determine data type of parameter $1"


class NullTest(AdaptTestCase):
    """SQL NULL in every position."""

    def test_null_parameter(self) -> None:
        self.assertEqual(self.one("select %s", (None,)), (None,))
        self.assertEqual(self.oids, [25])
        self.assertEqual(self.one("select %s::int4", (None,)), (None,))
        self.assertEqual(self.oids, [23])
        self.assertEqual(self.one("select coalesce(%s, 5)", (None,)), (5,))
        self.fails(e.DatabaseError, UNTYPED, "select %s is null", (None,))
        self.assertEqual(self.one("select %s::text is null", (None,)), (True,))

    def test_null_in_columns_and_arrays(self) -> None:
        self.query("create table n (id int4, i int4, t text, b bytea, a int4[])")
        self.query(
            "insert into n values (%s, %s, %s, %s, %s)",
            (1, None, None, None, None),
        )
        self.query(
            "insert into n values (%s, %s, %s, %s, %s)",
            (2, 5, "", b"", [None, 1]),
        )
        self.assertEqual(
            self.query("select * from n order by id"),
            [(1, None, None, None, None), (2, 5, "", b"", [None, 1])],
        )
        self.assertEqual(self.query("select * from n where i = %s", (None,)), [])
        self.assertEqual(self.one("select %s", ([None, None],)), ("{NULL,NULL}",))


class NumberTest(AdaptTestCase):
    """bool, integers, floats and numeric."""

    def test_columns(self) -> None:
        self.query(
            "create table t (b bool, i2 int2, i4 int4, i8 int8, o oid, f4 float4,"
            " f8 float8, n numeric, n2 numeric(10,2))"
        )
        row = (
            True, 32767, -2147483648, 9223372036854775807, 4294967295, 1.5, 0.1,
            Decimal("12345678901234567890.123456789"), Decimal("12345.678"),
        )
        self.query("insert into t values (%s, %s, %s, %s, %s, %s, %s, %s, %s)", row)
        self.assertEqual(
            self.one("select * from t"), row[:8] + (Decimal("12345.68"),)
        )
        self.assertEqual(self.oids, [16, 21, 23, 20, 26, 700, 701, 1700, 1700])
        self.assertEqual(
            self.one("select not %s, %s and true", (True, False)),
            (False, False),
        )

    def test_integer_type_follows_magnitude(self) -> None:
        row = self.one(
            "select %s, %s, %s, %s", (1, 2**31 - 1, 2**31, 2**63)
        )
        self.assertEqual(row, (1, 2147483647, 2147483648, Decimal(2**63)))
        self.assertEqual(self.oids, [23, 23, 20, 1700])
        self.assertEqual(
            self.one("select pg_typeof(%s)::text, pg_typeof(%s)::text", (1, 2**40)),
            ("integer", "bigint"),
        )

    def test_integers_in_expressions(self) -> None:
        eq = self.assertEqual
        eq(self.one("select %s + 1, %s + %s", (1, 32767, 32767)), (2, 65534))
        eq(self.one("select repeat('ab', %s), 'a' || %s", (2, 1)), ("abab", "a1"))
        eq(self.one("select date '2000-01-01' + %s", (1,))[0].isoformat(), "2000-01-02")
        eq(
            self.one("select %s = any('{1,2}'::int4[]), %s * 2.5", (1, 1)),
            (True, Decimal("2.5")),
        )
        eq(self.query("select generate_series(1, %s)", (3,)), [(1,), (2,), (3,)])
        self.fails(
            e.DatabaseError,
            "22003: integer out of range",
            "select %s + 1",
            (2**31 - 1,),
        )

    def test_integers_into_other_columns(self) -> None:
        self.query("create table t (i2 int2, i8 int8, n numeric, f float8, t text)")
        self.query("insert into t values (%s, %s, %s, %s, %s)", (1, 1, 1, 1, 1))
        self.assertEqual(self.one("select * from t"), (1, 1, Decimal("1"), 1.0, "1"))
        self.fails(
            e.DatabaseError, "22003: smallint out of range",
            "insert into t (i2) values (%s)", (40000,),
        )

    def test_float_specials(self) -> None:
        row = self.one(
            "select %s, %s, %s, %s", (float("inf"), float("-inf"), float("nan"), -0.0)
        )
        self.assertEqual(row[:2], (math.inf, -math.inf))
        self.assertTrue(math.isnan(row[2]))
        self.assertEqual(math.copysign(1.0, row[3]), -1.0)
        self.assertEqual(self.oids, [701, 701, 701, 701])
        self.assertEqual(self.one("select %s * 2, %s + 1.5", (1.5, 1.5)), (3.0, 3.0))
        row = self.one("select 1e-5::float8, 1e16::float8, 16777216::float4")
        self.assertEqual(row, (1e-05, 1e16, 16777216.0))

    def test_numeric_is_exact(self) -> None:
        eq = self.assertEqual
        big = Decimal("123456789012345678901234567890.123456789012345678901234567890")
        eq(self.one("select %s, %s + 1", (big, Decimal("9007199254740993"))),
           (big, Decimal("9007199254740994")))
        eq(self.one("select %s * 2, %s + 1.5", (Decimal("1.50"), Decimal("1.50"))),
           (Decimal("3.00"), Decimal("3.00")))
        row = self.one(
            "select %s, %s, %s",
            (Decimal("Infinity"), Decimal("-Infinity"), Decimal("sNaN")),
        )
        eq(row[:2], (Decimal("Infinity"), Decimal("-Infinity")))
        self.assertTrue(row[2].is_nan())
        row = self.one("select %s, %s", (Decimal("1E+2"), Decimal("0E-7")))
        eq([format(v, "f") for v in row], ["100", "0.0000000"])
        row = self.one("select 0.1::numeric + 0.2::numeric, 1e-20::numeric, 1/2.0")
        eq(
            [format(v, "f") for v in row],
            ["0.3", "0.00000000000000000001", "0.50000000000000000000"],
        )


class TextTest(AdaptTestCase):
    """str, the text types and bytea."""

    def test_text_columns(self) -> None:
        self.query("create table t (t text, v varchar(5), c char(5), n name)")
        text = "\u0107 \U0001F600 it's \"q\" \\ back\nline"
        self.query("insert into t values (%s, %s, %s, %s)", (text, "abc", "ab", "nm"))
        self.assertEqual(self.one("select * from t"), (text, "abc", "ab   ", "nm"))
        self.assertEqual(self.oids, [25, 1043, 1042, 19])
        self.assertEqual(
            self.one("select length(%s), octet_length(%s)", ("\u0107 \U0001F600",) * 2),
            (3, 7),
        )
        self.assertEqual(self.one("select %s", ("",)), ("",))

    def test_str_is_untyped(self) -> None:
        eq = self.assertEqual
        eq(
            self.one("select %s, %s || 'x', upper(%s)", ("abc",) * 3),
            ("abc", "abcx", "ABC"),
        )
        eq(self.oids, [25, 25, 25])
        eq(self.one("select %s = 'abc', %s like 'a%%'", ("abc", "abc")), (True, True))
        self.query("create table t (i int4, d date, j jsonb, u uuid, b bool)")
        self.query(
            "insert into t values (%s, %s, %s, %s, %s)",
            (
                "5", "2000-01-02", '{"a": 1}',
                "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", "true",
            ),
        )
        row = self.one("select i, d::text, j, u::text, b from t where i = %s", ("5",))
        eq(
            row,
            (5, "2000-01-02", {"a": 1}, "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", True),
        )
        self.fails(e.DatabaseError, UNTYPED, "select concat(%s, 1)", ("abc",))
        eq(self.one("select concat(%s::text, 1)", ("abc",)), ("abc1",))

    def test_str_text_dumper(self) -> None:
        self.context.adapters.register_dumper(str, StrTextDumper)
        self.assertEqual(
            self.one("select concat(%s, 1), pg_typeof(%s)::text", ("abc", "x")),
            ("abc1", "text"),
        )
        self.query("create table t (i int4)")
        self.fails(
            e.DatabaseError,
            '42804: column "i" is of type integer but expression is of type text',
            "insert into t values (%s)",
            ("5",),
        )

    def test_bytea(self) -> None:
        eq = self.assertEqual
        self.query("create table t (b bytea)")
        self.query(
            "insert into t values (%s), (%s), (%s)",
            (ALL_BYTES, b"", bytearray(b"ab")),
        )
        eq(self.query("select b from t"), [(ALL_BYTES,), (b"",), (b"ab",)])
        eq(self.oids, [17])
        eq(self.one("select length(%s), md5(%s)", (ALL_BYTES, memoryview(b"\x01\x02"))),
           (256, "0cb988d042a7f28dd5fe2b55b3f5ac7a"))
        self.query("set bytea_output = 'escape'")
        eq(self.query("select b from t"), [(ALL_BYTES,), (b"",), (b"ab",)])
        eq(self.one("select %s::bytea, 'abc'::bytea", (b"\\x",)), (b"\\x", b"abc"))

    def test_types_without_a_loader_load_as_str(self) -> None:
        row = self.one(
            "select '192.168.0.1/24'::inet, point(1,2), '[1,5)'::int4range,"
            " 'x'::\"char\", '101'::bit(3), row(1,'a'), '1 2'::oidvector"
        )
        self.assertEqual(
            row,
            ("192.168.0.1/24", "(1,2)", "[1,5)", "x", "101", "(1,a)", "1 2"),
        )
        self.assertEqual(self.oids, [869, 600, 3904, 18, 1560, 2249, 30])


class PlaceholderTest(AdaptTestCase):
    """What the server answers for the placeholder cases of the converter."""

    def test_literal_percent(self) -> None:
        eq = self.assertEqual
        eq(self.one("select '100%'"), ("100%",))
        eq(self.one("select '%s', '%%'"), ("%s", "%%"))
        eq(self.one("select '100%%', %s", (1,)), ("100%", 1))
        eq(self.one("select 10 %% 3", ()), (1,))
        eq(self.one("select 10 % 3"), (1,))

    def test_named_and_repeated(self) -> None:
        self.assertEqual(
            self.one("select %(a)s, %(b)s, %(a)s", {"a": 1, "b": "two", "c": 3}),
            (1, "two", 1),
        )
        self.assertEqual(self.oids, [23, 25, 23])
        self.assertEqual(self.one("select 1", {"a": 1}), (1,))

    def test_several_statements_need_no_parameters(self) -> None:
        self.assertEqual(self.one("select 1; select 2"), (2,))
        self.fails(
            e.DatabaseError,
            "42601: cannot insert multiple commands into a prepared statement",
            "select 1; select 2",
            (),
        )

    def test_sql_is_not_parsed(self) -> None:
        eq = self.assertEqual
        for query in (
            "select '%s'", 'select 1 as "%s"', "select 1 -- %s", "select 1 /* %s */",
            "select $$%s$$",
        ):
            self.fails(e.DatabaseError, UNTYPED, query, ("x",))
        eq(self.one("select '%s'", (5,)), ("$1",))
        eq(self.one("select 1 -- %s", (5,)), (1,))
        eq(self.one("select $q$ %(a)s $q$, %(a)s", {"a": "x"}), (" $1 ", "x"))
        self.fails(
            e.DatabaseError,
            "42P18: could not determine data type of parameter $2",
            "select %s0",
            (1,),
        )
