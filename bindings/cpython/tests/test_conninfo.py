"""Tests of the connection-string functions."""
from __future__ import annotations

import unittest

from stuntgres import errors as e
from stuntgres.conninfo import _quote, connect_timeout, conninfo_to_dict
from stuntgres.conninfo import make_conninfo
from tests import support


class ConninfoUnitTest(unittest.TestCase):
    def test_quote(self) -> None:
        cases = {
            "abc": "abc",
            "x=y": "x=y",
            "": "''",
            "a b": "'a b'",
            "tab\there": "'tab\there'",
            "it's": "'it\\'s'",
            "back\\slash": "'back\\\\slash'",
            "\u017c": "\u017c",
        }
        for value, quoted in cases.items():
            self.assertEqual(_quote(value), quoted, value)

    def test_connect_timeout(self) -> None:
        self.assertIsNone(connect_timeout({}))
        cases = {
            "0": None, 0: None, "-1": None, "1": 2.0, 1: 2.0, "2": 2.0, "10": 10.0,
            2.9: 2.0, 30: 30.0,
        }
        for value, seconds in cases.items():
            self.assertEqual(connect_timeout({"connect_timeout": value}), seconds)
        for value in ("x", "", "1.5"):
            with self.assertRaises(e.ProgrammingError) as caught:
                connect_timeout({"connect_timeout": value})
            self.assertEqual(
                str(caught.exception), f"bad value for connect_timeout: {value!r}"
            )

    def test_nothing_to_do_needs_no_library(self) -> None:
        self.assertEqual(make_conninfo(), "")
        self.assertEqual(conninfo_to_dict(), {})
        self.assertEqual(
            conninfo_to_dict("", connect_timeout=5), {"connect_timeout": 5}
        )


class ConninfoTest(support.LibraryTestCase):
    def test_string_alone_is_checked_and_kept(self) -> None:
        self.assertEqual(make_conninfo("host=h dbname=d"), "host=h dbname=d")
        self.assertEqual(make_conninfo("postgresql://u@h/d"), "postgresql://u@h/d")

    def test_merge(self) -> None:
        self.assertEqual(
            make_conninfo("host=h", dbname="d", port=5433), "host=h dbname=d port=5433"
        )
        self.assertEqual(
            make_conninfo("host=h dbname=d", dbname="x", host=None), "dbname=x"
        )
        self.assertEqual(make_conninfo("host=h", host=None), "")

    def test_values_are_quoted(self) -> None:
        self.assertEqual(
            make_conninfo(
                "", password="a b", application_name="it's", options="-c x=1\\2",
                user="",
            ),
            "password='a b' application_name='it\\'s' options='-c x=1\\\\2' user=''",
        )
        self.assertEqual(
            conninfo_to_dict(
                "password='a b' application_name='it\\'s' options='-c x=1\\\\2'"
            ),
            {"password": "a b", "application_name": "it's", "options": "-c x=1\\2"},
        )

    def test_uri(self) -> None:
        uri = "postgresql://u:p@h:5433/d?application_name=app"
        self.assertEqual(
            conninfo_to_dict(uri),
            {
                "user": "u", "password": "p", "dbname": "d", "host": "h",
                "port": "5433", "application_name": "app",
            },
        )
        self.assertEqual(
            make_conninfo(uri, connect_timeout=3),
            "user=u password=p dbname=d host=h port=5433 application_name=app"
            " connect_timeout=3",
        )

    def test_to_dict(self) -> None:
        self.assertEqual(
            conninfo_to_dict("host=h port=5433 dbname='a b'", user="u", port=None),
            {"dbname": "a b", "host": "h", "user": "u"},
        )

    def test_errors(self) -> None:
        cases = [
            (("host=h",), {"nosuch": "x"}, 'invalid connection option "nosuch"'),
            (("nosuch=x",), {}, 'invalid connection option "nosuch"'),
            (("host",), {}, 'missing "=" after "host" in connection info string'),
            (
                ("host='x",), {},
                "unterminated quoted string in connection info string",
            ),
            (
                ("postgresql://h/d?nosuch=1",), {},
                'invalid URI query parameter: "nosuch"',
            ),
        ]
        for args, kwargs, message in cases:
            with self.assertRaises(e.ProgrammingError) as caught:
                make_conninfo(*args, **kwargs)
            self.assertIs(type(caught.exception), e.ProgrammingError)
            self.assertEqual(str(caught.exception), message)
        with self.assertRaises(e.ProgrammingError):
            conninfo_to_dict("host")
