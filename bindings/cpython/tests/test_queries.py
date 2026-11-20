"""Tests of the placeholder converter (stuntgres/_queries.py)."""
from __future__ import annotations

import unittest
from typing import Any

from stuntgres import _queries as q
from stuntgres import errors as e


class QueriesTest(unittest.TestCase):
    """Conversion, parameter checks and the cache; no database."""

    def fails(self, cls: type, message: str, query: Any, params: Any) -> None:
        with self.assertRaises(cls) as caught:
            q.prepare(query, params)
        self.assertIs(type(caught.exception), cls)
        self.assertEqual(str(caught.exception), message)

    def test_without_parameters_the_query_is_unchanged(self) -> None:
        eq = self.assertEqual
        eq(q.prepare("select 1", None), (b"select 1", None))
        eq(q.prepare("select '100%'", None), (b"select '100%'", None))
        eq(
            q.prepare("select '%s', '%(a)s', '%%'", None),
            (b"select '%s', '%(a)s', '%%'", None),
        )
        eq(q.prepare("select 1; select 2", None), (b"select 1; select 2", None))
        eq(q.prepare(b"select 1", None), (b"select 1", None))

    def test_query_encoding(self) -> None:
        eq = self.assertEqual
        eq(q.prepare("select '\u0107'", None), (b"select '\xc4\x87'", None))
        eq(q.prepare("select '\u0107'", None, "latin2"), (b"select '\xe6'", None))
        eq(
            q.prepare("select '\u0107', %s", (1,), "latin2"),
            (b"select '\xe6', $1", (1,)),
        )
        eq(
            q.prepare(b"select %(\xb1)s", {"\u0105": 1}, "latin2"),
            (b"select $1", (1,)),
        )
        eq(q.to_bytes("a"), b"a")
        eq(q.to_bytes(b"\xff"), b"\xff")

    def test_positional(self) -> None:
        eq = self.assertEqual
        eq(q.prepare("select %s", (1,)), (b"select $1", (1,)))
        eq(q.prepare("select %s, %s", (1, "a")), (b"select $1, $2", (1, "a")))
        eq(q.prepare("select %s, %s", [1, 2]), (b"select $1, $2", [1, 2]))
        eq(q.prepare(b"select %s", (1,)), (b"select $1", (1,)))
        eq(
            q.prepare("insert into t values (%s, %s, %s)", (1, None, "x")),
            (b"insert into t values ($1, $2, $3)", (1, None, "x")),
        )
        eq(q.prepare("select 1", ()), (b"select 1", ()))
        eq(q.prepare("select 1", []), (b"select 1", []))

    def test_named(self) -> None:
        eq = self.assertEqual
        eq(q.prepare("select %(a)s", {"a": 1}), (b"select $1", (1,)))
        eq(
            q.prepare("select %(a)s, %(b)s, %(a)s", {"a": 1, "b": 2}),
            (b"select $1, $2, $1", (1, 2)),
        )
        eq(
            q.prepare("select %(b)s, %(a)s", {"a": 1, "b": 2}),
            (b"select $1, $2", (2, 1)),
        )
        eq(q.prepare("select %(a b-c)s", {"a b-c": 1}), (b"select $1", (1,)))
        eq(q.prepare("select %(\u0107)s", {"\u0107": 1}), (b"select $1", (1,)))

    def test_surplus_names_are_ignored(self) -> None:
        eq = self.assertEqual
        eq(q.prepare("select %(a)s", {"a": 1, "zz": 9}), (b"select $1", (1,)))
        eq(q.prepare("select 1", {}), (b"select 1", ()))
        eq(q.prepare("select 1", {"a": 1}), (b"select 1", ()))

    def test_text_format_placeholder(self) -> None:
        eq = self.assertEqual
        eq(q.prepare("select %t", (1,)), (b"select $1", (1,)))
        eq(q.prepare("select %(a)t", {"a": 1}), (b"select $1", (1,)))

    def test_binary_placeholder_is_not_supported(self) -> None:
        self.fails(
            e.NotSupportedError,
            "binary parameters are not supported: '%b' (use 's' instead of 'b')",
            "select %b",
            (1,),
        )
        self.fails(
            e.NotSupportedError,
            "binary parameters are not supported: '%(a)b' (use 's' instead of 'b')",
            "select %(a)b",
            {"a": 1},
        )

    def test_literal_percent(self) -> None:
        eq = self.assertEqual
        eq(q.prepare("select '100%%', %s", (1,)), (b"select '100%', $1", (1,)))
        eq(q.prepare("select 10 %% 3", ()), (b"select 10 % 3", ()))
        eq(q.prepare("select %%s", ()), (b"select %s", ()))
        eq(q.prepare("select %%%s", (1,)), (b"select %$1", (1,)))
        eq(q.prepare("select '%%(a)s'", {}), (b"select '%(a)s'", ()))
        hint = ": use %s or %(name)s for a parameter and %% for a literal percent sign"
        self.fails(
            e.ProgrammingError,
            'unsupported placeholder "%\'"' + hint,
            "select '100%'",
            (),
        )
        self.fails(
            e.ProgrammingError,
            'unsupported placeholder "%\'"' + hint,
            "select %s like 'a%'",
            ("x",),
        )
        self.fails(
            e.ProgrammingError, "unsupported placeholder '% '" + hint,
            "select 10 % 3", (),
        )
        self.fails(
            e.ProgrammingError,
            "incomplete placeholder: '%' at the end of the query"
            " (write '%%' for a literal percent sign)",
            "select 5 %",
            (),
        )

    def test_malformed_placeholders(self) -> None:
        hint = ": use %s or %(name)s for a parameter and %% for a literal percent sign"
        for bad, shown in (("%d", "'%d'"), ("%S", "'%S'"), ("%(a)d", "'%(a)d'")):
            self.fails(
                e.ProgrammingError,
                "unsupported placeholder " + shown + hint,
                "select " + bad,
                (1,),
            )
        self.fails(
            e.ProgrammingError,
            "incomplete placeholder: '%(a)' has no format character",
            "select %(a)",
            {"a": 1},
        )
        self.fails(
            e.ProgrammingError,
            "incomplete placeholder: '%(a' has no ')'",
            "select %(a",
            {"a": 1},
        )
        self.fails(
            e.ProgrammingError,
            "placeholder with an empty name: '%()'",
            "select %()s",
            {"": 1},
        )

    def test_mixed_styles(self) -> None:
        message = "positional (%s) and named (%(name)s) placeholders cannot be mixed"
        self.fails(e.ProgrammingError, message, "select %s, %(a)s", (1,))
        self.fails(e.ProgrammingError, message, "select %(a)s, %s", {"a": 1})

    def test_wrong_number_of_parameters(self) -> None:
        for query, params, text in (
            ("select %s, %s", (1,), "2 placeholders but 1"),
            ("select %s", (1, 2), "1 placeholders but 2"),
            ("select %s", (), "1 placeholders but 0"),
            ("select 1", (1,), "0 placeholders but 1"),
        ):
            self.fails(
                e.ProgrammingError,
                "the query has " + text + " parameters were passed",
                query,
                params,
            )

    def test_missing_names(self) -> None:
        self.fails(
            e.ProgrammingError, "query parameters missing: 'b'",
            "select %(a)s, %(b)s", {"a": 1},
        )
        self.fails(
            e.ProgrammingError, "query parameters missing: 'a', 'c'",
            "select %(a)s, %(b)s, %(c)s", {"b": 1},
        )

    def test_wrong_container(self) -> None:
        self.fails(
            e.ProgrammingError,
            "the query has positional placeholders (%s)"
            " but the parameters are a mapping",
            "select %s",
            {"a": 1},
        )
        for params in ((1,), [1]):
            self.fails(
                e.ProgrammingError,
                "the query has named placeholders (%(name)s)"
                " but the parameters are a sequence",
                "select %(a)s",
                params,
            )
        for params, name in (("x", "str"), (b"x", "bytes"), (5, "int"), ({1}, "set")):
            self.fails(
                TypeError,
                "query parameters must be a sequence or a mapping, got " + name,
                "select %s",
                params,
            )

    def test_query_type(self) -> None:
        cases = ((5, "int"), (None, "NoneType"), (bytearray(b"x"), "bytearray"))
        for query, name in cases:
            self.fails(
                TypeError, "the query must be str or bytes, got " + name, query, None
            )

    def test_sql_is_not_parsed(self) -> None:
        eq = self.assertEqual
        eq(q.prepare("select '%s'", ("x",)), (b"select '$1'", ("x",)))
        eq(q.prepare('select 1 as "%s"', ("x",)), (b'select 1 as "$1"', ("x",)))
        eq(q.prepare("select 1 -- %s", ("x",)), (b"select 1 -- $1", ("x",)))
        eq(q.prepare("select 1 /* %s */", ("x",)), (b"select 1 /* $1 */", ("x",)))
        eq(q.prepare("select $$%s$$", ("x",)), (b"select $$$1$$", ("x",)))
        eq(
            q.prepare("select $q$ %(a)s $q$, %(a)s", {"a": "x"}),
            (b"select $q$ $1 $q$, $1", ("x",)),
        )
        eq(q.prepare("select %s0", (1,)), (b"select $10", (1,)))
        eq(q.prepare("select $1, %s", (5,)), (b"select $1, $1", (5,)))

    def test_convert_and_bind(self) -> None:
        eq = self.assertEqual
        eq(q.convert(b"select %s, %s"), q.ConvertedQuery(b"select $1, $2", None, 2))
        eq(
            q.convert(b"select %(a)s, %(b)s, %(a)s"),
            q.ConvertedQuery(b"select $1, $2, $1", ("a", "b"), 2),
        )
        eq(q.convert(b"select 1"), q.ConvertedQuery(b"select 1", None, 0))
        params = [1, 2]
        self.assertIs(q.bind(q.convert(b"select %s, %s"), params), params)

    def test_cache(self) -> None:
        query = b"select %s -- cache"
        self.assertIs(q.convert(query), q.convert(query))
        before = q._convert_cached.cache_info()
        big = b"select " + b", ".join([b"%s"] * 2000)
        self.assertGreater(len(big), q.MAX_CACHED_LENGTH)
        self.assertEqual(q.convert(big).count, 2000)
        self.assertEqual(q.convert(big).count, 2000)
        after = q._convert_cached.cache_info()
        self.assertEqual((after.hits, after.misses), (before.hits, before.misses))
        self.assertEqual(after.maxsize, 512)
