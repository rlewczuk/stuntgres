"""Tests of the row factories."""
from __future__ import annotations

import unittest
from typing import Any

from stuntgres import rows


class FakeColumn:
    def __init__(self, name: str) -> None:
        self.name = name


class FakeCursor:
    """What a row factory reads of a cursor."""

    def __init__(self, *names: str) -> None:
        self.description: Any = [FakeColumn(name) for name in names]


class RowsTest(unittest.TestCase):
    def test_tuple_row(self) -> None:
        make = rows.tuple_row(FakeCursor("a", "b"))
        self.assertIs(make, tuple)
        values = (1, "x")
        self.assertIs(make(values), values)

    def test_dict_row(self) -> None:
        make = rows.dict_row(FakeCursor("a", "b"))
        self.assertEqual(make((1, "x")), {"a": 1, "b": "x"})
        self.assertEqual(list(make((1, "x"))), ["a", "b"])
        self.assertIsNot(make((1, "x")), make((1, "x")))

    def test_dict_row_duplicate_names(self) -> None:
        make = rows.dict_row(FakeCursor("a", "a", "?column?"))
        self.assertEqual(make((1, 2, 3)), {"a": 2, "?column?": 3})

    def test_namedtuple_row(self) -> None:
        make = rows.namedtuple_row(FakeCursor("a", "b"))
        row = make((1, "x"))
        self.assertEqual(row, (1, "x"))
        self.assertEqual((row.a, row.b), (1, "x"))
        self.assertEqual(type(row).__name__, "Row")
        self.assertEqual(row._fields, ("a", "b"))
        self.assertEqual(repr(row), "Row(a=1, b='x')")

    def test_namedtuple_row_renames_bad_names(self) -> None:
        make = rows.namedtuple_row(FakeCursor("a", "?column?", "a", "class", "_x", ""))
        row = make((1, 2, 3, 4, 5, 6))
        self.assertEqual(row._fields, ("a", "_1", "_2", "_3", "_4", "_5"))
        self.assertEqual(row.a, 1)

    def test_namedtuple_class_is_cached(self) -> None:
        first = rows.namedtuple_row(FakeCursor("a", "b"))((1, 2))
        second = rows.namedtuple_row(FakeCursor("a", "b"))((3, 4))
        other = rows.namedtuple_row(FakeCursor("a", "c"))((5, 6))
        self.assertIs(type(first), type(second))
        self.assertIsNot(type(first), type(other))

    def test_no_columns(self) -> None:
        self.assertEqual(rows.dict_row(FakeCursor())(()), {})
        self.assertEqual(rows.namedtuple_row(FakeCursor())(()), ())

    def test_no_description(self) -> None:
        cursor = FakeCursor()
        cursor.description = None
        self.assertEqual(rows.dict_row(cursor)(()), {})
        self.assertEqual(rows.namedtuple_row(cursor)(())._fields, ())
