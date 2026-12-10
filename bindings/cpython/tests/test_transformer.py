"""Tests of the Transformer (stuntgres/_transformer.py); no database."""
from __future__ import annotations

import unittest
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from stuntgres._transformer import Transformer
from tests.adapt_util import FakeConnection, FakePGconn

MADE: list[str] = []


class FakeResult:
    """What the Transformer reads of a pq.PGresult."""

    def __init__(
        self,
        rows: list[tuple[bytes | None, ...]],
        oids: list[int],
        formats: list[int] | None = None,
    ) -> None:
        self.rows = rows
        self.oids = oids
        self.formats = formats or [0] * len(oids)
        self.get_rows_calls = 0

    @property
    def ntuples(self) -> int:
        """Number of rows."""
        return len(self.rows)

    @property
    def nfields(self) -> int:
        """Number of columns."""
        return len(self.oids)

    def ftype(self, column: int) -> int:
        """Type OID of a column."""
        return self.oids[column]

    def fformat(self, column: int) -> int:
        """Format of a column."""
        return self.formats[column]

    def get_rows(self, first: int, last: int) -> list[tuple[bytes | None, ...]]:
        """Rows first..last-1, clamped like pq.PGresult.get_rows."""
        self.get_rows_calls += 1
        return self.rows[max(first, 0):min(last, len(self.rows))]


class IntDumper(adapt.Dumper):
    """int -> int4, or int8 above 99, to test value-dependent OIDs."""

    oid = 23

    def __init__(self, cls: type, context: adapt.AdaptContext | None = None) -> None:
        super().__init__(cls, context)
        MADE.append("IntDumper")

    def dump(self, obj: Any) -> bytes:
        return b"%d" % obj

    def dump_typed(self, obj: Any) -> tuple[bytes, int]:
        return self.dump(obj), 20 if obj > 99 else 23


class StrDumper(adapt.Dumper):
    """str -> unknown, in the encoding of the context."""

    def __init__(self, cls: type, context: adapt.AdaptContext | None = None) -> None:
        super().__init__(cls, context)
        self.encoding = adapt.context_encoding(context)

    def dump(self, obj: Any) -> bytes:
        return str(obj).encode(self.encoding)


class IntLoader(adapt.Loader):
    """Load decimal digits; counts its instances."""

    def __init__(self, oid: int, context: adapt.AdaptContext | None = None) -> None:
        super().__init__(oid, context)
        MADE.append(f"IntLoader {oid}")

    def load(self, data: bytes) -> int:
        return int(data)


class TextLoader(adapt.Loader):
    """The fallback: decode in the encoding of the context."""

    def __init__(self, oid: int, context: adapt.AdaptContext | None = None) -> None:
        super().__init__(oid, context)
        self.encoding = adapt.context_encoding(context)
        MADE.append(f"TextLoader {oid}")

    def load(self, data: bytes) -> str:
        return data.decode(self.encoding)


def make(encoding: str = "utf-8") -> tuple[Transformer, FakeConnection]:
    """A transformer on a connection with the four adapters above."""
    m = adapt.AdaptersMap()
    m.register_dumper(int, IntDumper)
    m.register_dumper(str, StrDumper)
    m.register_loader(23, IntLoader)
    m.register_loader(20, IntLoader)
    m.register_loader(0, TextLoader)
    conn = FakeConnection(FakePGconn({}, encoding), m)
    return Transformer(conn), conn


class TransformerTest(unittest.TestCase):
    """Dumping parameters and loading rows with fakes."""

    def setUp(self) -> None:
        MADE.clear()

    def test_context(self) -> None:
        tx, conn = make("iso8859-2")
        self.assertIs(tx.adapters, conn.adapters)
        self.assertIs(tx.connection, conn)
        self.assertEqual(tx.encoding, "iso8859-2")
        self.assertIsNone(tx.pgresult)
        self.assertIs(Transformer.from_context(tx), tx)
        other = Transformer.from_context(conn)
        self.assertIsNot(other, tx)
        self.assertIs(other.adapters, conn.adapters)

    def test_without_context_uses_the_global_map(self) -> None:
        tx = Transformer()
        self.assertIs(tx.adapters, adapt.context_adapters(None))
        self.assertIsNone(tx.connection)
        self.assertEqual(tx.encoding, "utf-8")

    def test_map_as_context(self) -> None:
        m = adapt.AdaptersMap()
        tx = Transformer(m)
        self.assertIs(tx.adapters, m)
        self.assertIsNone(tx.connection)

    def test_dump_sequence(self) -> None:
        tx, _ = make()
        self.assertEqual(
            tx.dump_sequence([1, None, "a", 100, 2]),
            ([b"1", None, b"a", b"100", b"2"], [23, 0, 0, 20, 23]),
        )
        self.assertEqual(tx.dump_sequence([]), ([], []))
        self.assertEqual(tx.dump_sequence((None,)), ([None], [0]))
        self.assertEqual(MADE, ["IntDumper"])

    def test_dumper_gets_the_transformer_as_context(self) -> None:
        tx, _ = make("iso8859-2")
        dumper = tx.get_dumper(str)
        self.assertIs(dumper.context, tx)
        self.assertIs(dumper.cls, str)
        self.assertIs(tx.get_dumper(str), dumper)
        self.assertEqual(tx.dump_sequence(["\u0105"]), ([b"\xb1"], [0]))

    def test_dump_unknown_type(self) -> None:
        tx, _ = make()
        with self.assertRaises(e.ProgrammingError) as caught:
            tx.dump_sequence([1, 1.5])
        self.assertEqual(
            str(caught.exception), "cannot adapt type 'float' as a query parameter"
        )

    def test_subclass_gets_its_own_instance(self) -> None:
        tx, _ = make()
        self.assertEqual(tx.dump_sequence([True, 5]), ([b"1", b"5"], [23, 23]))
        self.assertIs(tx.get_dumper(bool).cls, bool)
        self.assertIsNot(tx.get_dumper(bool), tx.get_dumper(int))

    def test_load_rows(self) -> None:
        tx, _ = make()
        result = FakeResult(
            [
                (b"1", b"x", b"10", None),
                (b"2", None, b"20", b"7"),
                (b"3", b"", b"30", b"8"),
            ],
            [23, 25, 23, 20],
        )
        tx.set_pgresult(result)
        self.assertIs(tx.pgresult, result)
        self.assertEqual(MADE, ["IntLoader 23", "TextLoader 25", "IntLoader 20"])
        self.assertEqual(
            tx.load_rows(0, 3), [(1, "x", 10, None), (2, None, 20, 7), (3, "", 30, 8)]
        )
        self.assertEqual(tx.load_rows(1, 2), [(2, None, 20, 7)])
        self.assertEqual(tx.load_rows(2, 99), [(3, "", 30, 8)])
        self.assertEqual(tx.load_rows(3, 3), [])
        self.assertEqual(result.get_rows_calls, 4)
        self.assertEqual(len(MADE), 3)

    def test_load_row(self) -> None:
        tx, _ = make()
        tx.set_pgresult(FakeResult([(b"1",), (b"2",)], [23]))
        self.assertEqual(tx.load_row(1), (2,))
        self.assertIsNone(tx.load_row(2))
        self.assertIsNone(tx.load_row(-1))
        self.assertEqual(tx.load_row(0, list), [1])

    def test_make_row(self) -> None:
        tx, _ = make()
        tx.set_pgresult(FakeResult([(b"1", b"a"), (b"2", None)], [23, 25]))
        rows = tx.load_rows(0, 2, lambda row: dict(zip("xy", row)))
        self.assertEqual(rows, [{"x": 1, "y": "a"}, {"x": 2, "y": None}])

    def test_new_loaders_for_every_result(self) -> None:
        tx, conn = make()
        tx.set_pgresult(FakeResult([(b"a",)], [25]))
        self.assertEqual(tx.load_rows(0, 1), [("a",)])
        conn.pgconn.encoding = "iso8859-2"
        tx.set_pgresult(FakeResult([(b"\xb1",)], [25]))
        self.assertEqual(MADE, ["TextLoader 25", "TextLoader 25"])
        self.assertEqual(tx.load_rows(0, 1), [("\u0105",)])

    def test_no_result(self) -> None:
        tx, _ = make()
        with self.assertRaises(e.InterfaceError) as caught:
            tx.load_rows(0, 1)
        self.assertEqual(str(caught.exception), "no result to load rows from")
        tx.set_pgresult(FakeResult([(b"1",)], [23]))
        tx.set_pgresult(None)
        self.assertIsNone(tx.pgresult)
        with self.assertRaises(e.InterfaceError):
            tx.load_row(0)

    def test_result_without_columns(self) -> None:
        tx, _ = make()
        tx.set_pgresult(FakeResult([], []))
        self.assertEqual(tx.load_rows(0, 5), [])

    def test_get_loader_and_fallback(self) -> None:
        tx, _ = make()
        loader = tx.get_loader(23)
        self.assertIsInstance(loader, IntLoader)
        self.assertIs(loader.context, tx)
        self.assertIsNot(tx.get_loader(23), loader)
        fallback = tx.get_loader(600)
        self.assertIsInstance(fallback, TextLoader)
        self.assertEqual(fallback.oid, 600)
        empty = Transformer(adapt.AdaptersMap())
        with self.assertRaises(e.InterfaceError) as caught:
            empty.get_loader(600)
        self.assertEqual(
            str(caught.exception),
            "no loader for the type with OID 600 and no fallback loader",
        )

    def test_load_sequence(self) -> None:
        tx, _ = make()
        tx.set_loader_types([23, 25, 20])
        self.assertEqual(tx.load_sequence([b"1", None, b"5"]), (1, None, 5))
        self.assertEqual(tx.load_sequence((b"2", b"z", None)), (2, "z", None))
        with self.assertRaises(e.InterfaceError) as caught:
            tx.load_sequence([b"1"])
        self.assertEqual(
            str(caught.exception), "cannot load a record of 1 values with 3 loaders"
        )

    def test_result_settings_protocol_and_fallback(self) -> None:
        pgconn = FakePGconn(
            {
                b"DateStyle": b"ISO, MDY",
                b"IntervalStyle": b"postgres",
                b"TimeZone": b"UTC",
            },
            encoding="iso8859-1",
        )
        conn = FakeConnection(pgconn)
        tx = Transformer(conn)
        self.assertIsInstance(tx, adapt._SettingsContext)
        self.assertIsNone(tx.result_settings)
        tx._capture_result_settings([FakeResult([(b"1",)], [23])])
        self.assertIsNotNone(tx.result_settings)

        pgconn.status = 1
        pgconn.encoding = "utf-8"
        pgconn.parameters[b"DateStyle"] = b"SQL, DMY"
        self.assertEqual(adapt._loader_encoding(tx), "iso8859-1")
        self.assertEqual(adapt._loader_parameter(tx, b"DateStyle"), b"ISO, MDY")
        self.assertEqual(adapt._loader_parameter(tx, b"IntervalStyle"), b"postgres")
        self.assertEqual(adapt._loader_parameter(tx, b"TimeZone"), b"UTC")
        self.assertIsNone(adapt._loader_parameter(tx, b"other"))

        standalone = FakeConnection(
            FakePGconn({b"DateStyle": b"ISO, DMY"}, encoding="iso8859-2")
        )
        self.assertNotIsInstance(standalone, adapt._SettingsContext)
        self.assertEqual(adapt._loader_encoding(standalone), "iso8859-2")
        self.assertEqual(adapt._loader_parameter(standalone, b"DateStyle"), b"ISO, DMY")
