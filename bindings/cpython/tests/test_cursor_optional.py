"""Tests of the PEP 249 members that do nothing in this driver."""
from __future__ import annotations

from stuntgres.cursor import Cursor
from tests.dbapi_util import ConnTestCase


class OptionalTest(ConnTestCase):
    def test_sizes_are_accepted_and_ignored(self) -> None:
        cur = self.connect().cursor()
        self.assertIsNone(cur.setinputsizes((25, None)))
        self.assertIsNone(cur.setinputsizes([]))
        self.assertIsNone(cur.setoutputsize(1000))
        self.assertIsNone(cur.setoutputsize(2000, 0))
        cur.execute("select %s, repeat('x', 3000)", ("abc",))
        cur.setoutputsize(10, 1)
        self.assertEqual(cur.fetchone(), ("abc", "x" * 3000))

    def test_lastrowid(self) -> None:
        conn = self.connect()
        cur = conn.cursor()
        self.assertIsNone(cur.lastrowid)
        cur.execute("create table t (id serial primary key, v text)")
        cur.execute("insert into t (v) values ('a')")
        self.assertIsNone(cur.lastrowid)
        cur.execute("insert into t (v) values ('b') returning id")
        self.assertIsNone(cur.lastrowid)
        self.assertEqual(cur.fetchone(), (2,))

    def test_members_that_are_left_out(self) -> None:
        cur = self.connect().cursor()
        for name in ("callproc", "messages", "errorhandler"):
            self.assertFalse(hasattr(cur, name), name)
            self.assertFalse(hasattr(Cursor, name), name)
        for name in ("messages", "errorhandler"):
            self.assertFalse(hasattr(cur.connection, name), name)

    def test_after_close(self) -> None:
        cur = self.connect().cursor()
        cur.close()
        cur.setinputsizes((1,))
        cur.setoutputsize(1)
        self.assertIsNone(cur.lastrowid)
