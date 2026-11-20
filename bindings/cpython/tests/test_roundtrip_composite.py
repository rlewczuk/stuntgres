"""Round trips of uuid, json, jsonb and arrays, and the registry on a connection."""
from __future__ import annotations

import datetime as dt
import json
import uuid
from decimal import Decimal
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from stuntgres.types.array import register_array
from stuntgres.types.json import Json, Jsonb, set_json_dumps, set_json_loads
from tests.adapt_db import AdaptTestCase

U = uuid.UUID("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11")
UTC = dt.timezone.utc
TD = dt.timedelta
DOC = {"a": [1, None, "x"], "b": {"c": 1.5}, "u": "\u0107\U0001F600"}


class Point:
    """A user type for the registry tests."""

    def __init__(self, x: float, y: float) -> None:
        self.x, self.y = x, y


class PointDumper(adapt.Dumper):
    """Point -> point."""

    oid = 600

    def dump(self, obj: Any) -> bytes:
        return b"(%g,%g)" % (obj.x, obj.y)


class PointLoader(adapt.Loader):
    """point -> (x, y)."""

    def load(self, data: bytes) -> tuple[float, float]:
        x, y = data.decode()[1:-1].split(",")
        return float(x), float(y)


class CharLoader(adapt.Loader):
    """"char" -> its code."""

    def load(self, data: bytes) -> int:
        return ord(data)


class UuidJsonTest(AdaptTestCase):
    """uuid, json and jsonb."""

    def test_uuid(self) -> None:
        self.query("create table t (u uuid, s text)")
        self.query("insert into t values (%s, %s)", (U, U))
        self.assertEqual(self.one("select * from t where u = %s", (U,)), (U, str(U)))
        self.assertEqual(self.oids, [2950, 25])
        row = self.one("select 'FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF'::uuid, %s", (U,))
        self.assertEqual(row, (uuid.UUID(int=2**128 - 1), U))

    def test_json_columns(self) -> None:
        self.query("create table t (j json, jb jsonb)")
        self.query("insert into t values (%s, %s)", (Json(DOC), Jsonb(DOC)))
        self.query("insert into t values (%s, %s)", (Jsonb(None), Json([1, "a", None])))
        self.assertEqual(
            self.query("select * from t"), [(DOC, DOC), (None, [1, "a", None])]
        )
        self.assertEqual(self.oids, [114, 3802])
        row = self.one("select j is null, jsonb_typeof(jb) from t limit 1 offset 1")
        self.assertEqual(row, (False, "array"))

    def test_json_expressions(self) -> None:
        eq = self.assertEqual
        row = self.one("select %s -> 'a', %s ->> 'u'", (Jsonb(DOC), Jsonb(DOC)))
        eq(row, ([1, None, "x"], "\u0107\U0001F600"))
        query = "select %s @> '{\"b\": {\"c\": 1.5}}', %s ? 'a'"
        eq(self.one(query, (Jsonb(DOC), Jsonb(DOC))), (True, True))
        row = self.one("select %s -> 'a', json_typeof(%s)", (Json(DOC), Json(DOC)))
        eq(row, ([1, None, "x"], "object"))
        query = "select pg_typeof(%s)::text, pg_typeof(%s)::text"
        eq(self.one(query, (Json(1), Jsonb(1))), ("json", "jsonb"))
        row = self.one(
            "select '{\"b\":1,\"a\":2,\"a\":3}'::jsonb, '1e100'::jsonb, '1.0'::jsonb"
        )
        eq(row, ({"a": 3, "b": 1}, 10**100, 1.0))

    def test_json_functions_of_a_connection(self) -> None:
        set_json_loads(lambda text: json.loads(text, parse_float=Decimal), self.context)
        set_json_dumps(lambda obj: json.dumps(obj, sort_keys=True), self.context)
        query = "select '{\"a\": 1.10}'::jsonb, '[1.5]'::json, %s::text"
        row = self.one(query, (Json({"b": 1, "a": 2}),))
        expected = ({"a": Decimal("1.10")}, [Decimal("1.5")], '{"a": 2, "b": 1}')
        self.assertEqual(row, expected)


class ArrayTest(AdaptTestCase):
    """Lists as parameters and arrays as results."""

    def test_columns(self) -> None:
        self.query(
            "create table t (i int4[], i8 int8[], n numeric[], f float8[], b bool[],"
            " t text[], v varchar[], by bytea[], d date[], tm time[], ts timestamp[],"
            " tsz timestamptz[], iv interval[], u uuid[], jb jsonb[])"
        )
        text = ["a", None, 'q"\\ ,{}', "", "NULL", " x ", "\u0107\U0001F600"]
        row = (
            [1, None, 3], [1, 2**40], [Decimal("1.50"), None], [1.5, float("inf")],
            [True, False, None], text, ["a", "b c"], [b"\x00\xff", b"", b'a\\b"c'],
            [dt.date(2000, 1, 2), None], [dt.time(3, 4, 5)],
            [dt.datetime(2000, 1, 2, 3, 4, 5, 6)],
            [dt.datetime(2000, 1, 2, tzinfo=UTC)], [TD(days=1, seconds=2)],
            [U, None], [Jsonb({"a": 'x "y"'}), Jsonb(None), None],
        )
        self.query("insert into t values (" + ", ".join(["%s"] * 15) + ")", row)
        expected = row[:14] + ([{"a": 'x "y"'}, None, None],)
        self.assertEqual(self.one("select * from t"), expected)
        oids = [
            1007, 1016, 1231, 1022, 1000, 1009, 1015, 1001, 1182, 1183, 1115, 1185,
            1187, 2951, 3807,
        ]
        self.assertEqual(self.oids, oids)

    def test_parameter_types(self) -> None:
        params = (
            [1], [2**40], [2**70], [1.5], [True], [b"x"], [dt.date(2000, 1, 2)],
            [dt.time(1, 2)], [dt.time(1, 2, tzinfo=UTC)], [dt.datetime(2000, 1, 2)],
            [dt.datetime(2000, 1, 2, tzinfo=UTC)], [TD(1)], [U], [Json(1)], [Jsonb(1)],
        )
        self.query("select " + ", ".join(["%s"] * 15), params)
        oids = [
            1007, 1016, 1231, 1022, 1000, 1001, 1182, 1183, 1270, 1115, 1185, 1187,
            2951, 199, 3807,
        ]
        self.assertEqual(self.oids, oids)

    def test_shapes(self) -> None:
        eq = self.assertEqual
        row = self.one(
            "select '{}'::int4[], '{{1,2},{3,4}}'::int4[], '[2:4]={1,2,3}'::int4[],"
            " '{{{1},{2}},{{3},{4}}}'::int4[], '{NULL}'::int4[],"
            " '[0:1][2:3]={{1,2},{3,4}}'::int4[], array[array[]::int4[]]"
        )
        expected = (
            [], [[1, 2], [3, 4]], [1, 2, 3], [[[1], [2]], [[3], [4]]], [None],
            [[1, 2], [3, 4]], [],
        )
        eq(row, expected)
        nested = [[1, 2], [3, 4]]
        row = self.one("select %s, array_dims(%s)", (nested, nested))
        eq(row, (nested, "[1:2][1:2]"))
        self.fails(
            e.DatabaseError,
            '22P02: malformed array literal: "{{"1","2"},{"3"}}"',
            "select %s",
            ([[1, 2], [3]],),
        )

    def test_expressions(self) -> None:
        eq = self.assertEqual
        items = [1, 2, 3]
        query = "select 2 = any(%s), array_length(%s, 1), %s[1]"
        eq(self.one(query, (items, items, items)), (True, 3, 1))
        query = "select %s || 4, %s @> array[1], %s = array[1,2,3]"
        eq(self.one(query, (items, items, items)), ([1, 2, 3, 4], True, True))
        query = "select x from generate_series(1, 5) x where x = any(%s)"
        eq(self.query(query, ([2, 4],)), [(2,), (4,)])
        words = ["a", "b"]
        row = self.one("select 'a' = any(%s), %s::text[]", (words, words))
        eq(row, (True, words))

    def test_untyped_lists(self) -> None:
        eq = self.assertEqual
        self.query("create table t (i int4[], t text[], d date[])")
        self.query("insert into t values (%s, %s, %s)", ([], [], [None]))
        row = (["1", "2"], ["a"], ["2000-01-02"])
        self.query("insert into t values (%s, %s, %s)", row)
        expected = [([], [], [None]), ([1, 2], ["a"], [dt.date(2000, 1, 2)])]
        eq(self.query("select * from t"), expected)
        row = self.one("select %s, %s, %s", ([], [None], ["a", "b"]))
        eq(row, ("{}", "{NULL}", '{"a","b"}'))
        eq(self.oids, [25, 25, 25])
        eq(self.one("select 1 = any(%s), %s::int4[]", ([], [])), (False, []))

    def test_untyped_list_cannot_be_subscripted(self) -> None:
        self.fails(
            e.DatabaseError,
            "42804: cannot subscript type unknown because it does not support"
            " subscripting",
            "select %s[1]",
            (["a", "b"],),
        )
        self.assertEqual(self.one("select (%s::text[])[1]", (["a", "b"],)), ("a",))

    def test_bytea_arrays_in_escape_output(self) -> None:
        self.query("set bytea_output = 'escape'")
        row = self.one("select %s", ([b"\x00\xff\\", b""],))
        self.assertEqual(row, ([b"\x00\xff\\", b""],))


class RegistryTest(AdaptTestCase):
    """Adapters registered on a connection."""

    def test_loader_and_dumper(self) -> None:
        adapters = self.context.adapters
        adapters.register_loader(600, PointLoader)
        adapters.register_dumper(Point, PointDumper)
        row = self.one("select %s, %s[0], point(3,4)", (Point(1, 2.5), Point(5, 6)))
        self.assertEqual(row, ((1.0, 2.5), 5.0, (3.0, 4.0)))
        self.assertEqual(self.oids, [600, 701, 600])

    def test_array_of_a_registered_type(self) -> None:
        self.context.adapters.register_loader(18, CharLoader)
        register_array(18, 1002, self.context)
        row = self.one("select array['a'::\"char\", null, 'b'], 'c'::\"char\"")
        self.assertEqual(row, ([97, None, 98], 99))

    def test_global_map_is_untouched(self) -> None:
        self.context.adapters.register_loader(600, PointLoader)
        register_array(18, 1002, self.context)
        defaults = adapt.context_adapters(None)
        self.assertIsNone(defaults.get_loader(600))
        self.assertIsNone(defaults.get_loader(1002))
        self.assertEqual(defaults.get_array_oid(18), 0)
        self.context = type(self.context)(self.pgconn)
        row = self.one("select point(1,2), array['a'::\"char\"]")
        self.assertEqual(row, ("(1,2)", "{a}"))
