"""Tests of stuntgres/types/json.py; no database."""
from __future__ import annotations

import json
import unittest
from decimal import Decimal
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from stuntgres._transformer import Transformer
from stuntgres.types import json as module
from stuntgres.types.json import Json, Jsonb
from tests.adapt_util import FakeConnection, FakePGconn


def connection(encoding: str = "utf-8") -> FakeConnection:
    """A connection whose map holds only the adapters of the module."""
    m = adapt.AdaptersMap()
    module.register_default_adapters(m)
    return FakeConnection(FakePGconn({}, encoding), m)


def dump(value: Any, encoding: str = "utf-8") -> tuple[bytes | None, int]:
    """Dump one parameter; return (text, oid)."""
    values, oids = Transformer(connection(encoding)).dump_sequence([value])
    return values[0], oids[0]


def load(oid: int, data: bytes, encoding: str = "utf-8") -> Any:
    """Load one json (114) or jsonb (3802) value."""
    return Transformer(connection(encoding)).get_loader(oid).load(data)


class JsonTest(unittest.TestCase):
    """The wrappers Json and Jsonb, and the json and jsonb types."""

    def test_wrappers(self) -> None:
        value = {"a": 1}
        wrapped = Json(value)
        self.assertIs(wrapped.obj, value)
        self.assertIsNone(wrapped.dumps)
        self.assertEqual(repr(wrapped), "Json({'a': 1})")
        self.assertEqual(repr(Jsonb([1])), "Jsonb([1])")
        self.assertIsInstance(Jsonb(1), Json)
        self.assertIs(Json(1, dumps=str).dumps, str)
        with self.assertRaises(AttributeError):
            wrapped.other = 1  # type: ignore[attr-defined]

    def test_dump(self) -> None:
        eq = self.assertEqual
        value = {"a": [1, None, "x"], "b": {"c": 1.5}, "u": "\u0107\U0001F600"}
        text = (
            b'{"a": [1, null, "x"], "b": {"c": 1.5}, "u": "\\u0107\\ud83d\\ude00"}'
        )
        eq(dump(Json(value)), (text, 114))
        eq(dump(Jsonb(value)), (text, 3802))
        eq(dump(Jsonb(None)), (b"null", 3802))
        eq(dump(Jsonb(5)), (b"5", 3802))
        eq(dump(Json([1, "a", None, True])), (b'[1, "a", null, true]', 114))
        eq(dump(Json("x")), (b'"x"', 114))

    def test_dump_with_own_function(self) -> None:
        eq = self.assertEqual

        def compact(obj: Any) -> str:
            return json.dumps(obj, separators=(",", ":"), ensure_ascii=False)

        eq(dump(Jsonb({"a": "\u0105"}, dumps=compact)), (b'{"a":"\xc4\x85"}', 3802))
        eq(
            dump(Json({"a": "\u0105"}, dumps=compact), "iso8859-2"),
            (b'{"a":"\xb1"}', 114),
        )
        eq(dump(Json(1, dumps=lambda obj: b"[1]")), (b"[1]", 114))
        eq(dump(Json(1, dumps=lambda obj: bytearray(b"[2]"))), (b"[2]", 114))

    def test_dict_needs_a_wrapper(self) -> None:
        with self.assertRaises(e.ProgrammingError) as caught:
            dump({"a": 1})
        self.assertEqual(
            str(caught.exception), "cannot adapt type 'dict' as a query parameter"
        )

    def test_load(self) -> None:
        eq = self.assertEqual
        text = b'{"a": 1, "b": [1, 2, null],   "c": "x"}'
        eq(load(114, text), {"a": 1, "b": [1, 2, None], "c": "x"})
        eq(load(3802, b'{"a": 1, "b": [1, 2, null], "c": "x"}'), load(114, text))
        self.assertIsNone(load(3802, b"null"))
        eq(load(3802, b"1"), 1)
        eq(load(3802, b"1.0"), 1.0)
        eq(load(3802, b'"s"'), "s")
        eq(load(3802, b"[]"), [])
        eq(load(3802, b"{}"), {})
        self.assertIs(load(3802, b"true"), True)
        eq(load(3802, b'{"a": 1.10}'), {"a": 1.1})
        eq(load(3802, b'"\xc3\xa9"'), "\u00e9")
        eq(load(3802, b'"\xf0\x9f\x98\x80"'), "\U0001F600")
        eq(load(114, b'"\\u00e9"'), "\u00e9")
        eq(load(3802, b'"\xb1"', "iso8859-2"), "\u0105")
        eq(load(3802, b"1" + b"0" * 100), 10**100)

    def test_set_json_loads(self) -> None:
        conn = connection()
        module.set_json_loads(lambda text: json.loads(text, parse_float=Decimal), conn)
        tx = Transformer(conn)
        self.assertEqual(
            tx.get_loader(3802).load(b'{"a": 1.10}'),
            {"a": Decimal("1.10")},
        )
        self.assertEqual(tx.get_loader(114).load(b"[1.5]"), [Decimal("1.5")])
        loader = conn.adapters.get_loader(3802)
        self.assertTrue(issubclass(loader, module.JsonbLoader))
        self.assertEqual(loader.__name__, "JsonbLoader")
        self.assertEqual(load(3802, b"1.5"), 1.5)

    def test_set_json_dumps(self) -> None:
        conn = connection()
        module.set_json_dumps(lambda obj: json.dumps(obj, sort_keys=True), conn)
        tx = Transformer(conn)
        self.assertEqual(
            tx.dump_sequence([Json({"b": 1, "a": 2}), Jsonb({"b": 1, "a": 2})]),
            ([b'{"a": 2, "b": 1}', b'{"a": 2, "b": 1}'], [114, 3802]),
        )
        self.assertEqual(
            tx.dump_sequence([Json({"b": 1, "a": 2}, dumps=str)]),
            ([b"{'b': 1, 'a': 2}"], [114]),
        )
        self.assertEqual(dump(Json({"b": 1, "a": 2})), (b'{"b": 1, "a": 2}', 114))

    def test_registration(self) -> None:
        m = adapt.AdaptersMap()
        module.register_default_adapters(m)
        self.assertIs(m.get_dumper(Json), module.JsonDumper)
        self.assertIs(m.get_dumper(Jsonb), module.JsonbDumper)
        self.assertIs(m.get_loader(114), module.JsonLoader)
        self.assertIs(m.get_loader(3802), module.JsonbLoader)
