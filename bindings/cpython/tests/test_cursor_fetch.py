"""Tests of fetchone, fetchmany, fetchall, iteration, scroll and rownumber."""
from __future__ import annotations

import datetime as dt
from decimal import Decimal

from stuntgres import errors as e
from stuntgres import rows
from tests.dbapi_util import ConnTestCase

SIX = "select g, 'r' || g from generate_series(1, 6) g"
NO_RESULT = "no result available: execute a statement first"
NO_ROWS = "the last statement returned no rows"


class FetchTest(ConnTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.conn = self.connect()
        self.cur = self.conn.cursor()

    def test_fetchone(self) -> None:
        cur = self.cur
        cur.execute("select g, 'r' || g from generate_series(1, 2) g")
        self.assertEqual(cur.rownumber, 0)
        self.assertEqual(cur.fetchone(), (1, "r1"))
        self.assertEqual(cur.rownumber, 1)
        self.assertEqual(cur.fetchone(), (2, "r2"))
        self.assertEqual(cur.rownumber, 2)
        self.assertIsNone(cur.fetchone())
        self.assertIsNone(cur.fetchone())
        self.assertEqual(cur.rownumber, 2)
        self.assertEqual(cur.rowcount, 2)

    def test_fetchmany(self) -> None:
        cur = self.cur
        cur.execute(SIX)
        self.assertEqual(cur.fetchmany(), [(1, "r1")])
        self.assertEqual(cur.fetchmany(2), [(2, "r2"), (3, "r3")])
        cur.arraysize = 2
        self.assertEqual(cur.fetchmany(), [(4, "r4"), (5, "r5")])
        self.assertEqual(cur.fetchmany(10), [(6, "r6")])
        self.assertEqual(cur.fetchmany(10), [])
        self.assertEqual(cur.fetchmany(), [])
        self.assertEqual(cur.rownumber, 6)
        cur.execute(SIX)
        self.assertEqual(cur.fetchmany(0), [])
        self.assertEqual(cur.fetchmany(-3), [])
        self.assertEqual(cur.rownumber, 0)
        self.assertEqual(len(cur.fetchmany(100)), 6)

    def test_fetchall(self) -> None:
        cur = self.cur
        cur.execute(SIX)
        self.assertEqual(cur.fetchone(), (1, "r1"))
        self.assertEqual(
            cur.fetchall(), [(2, "r2"), (3, "r3"), (4, "r4"), (5, "r5"), (6, "r6")]
        )
        self.assertEqual(cur.fetchall(), [])
        self.assertIsNone(cur.fetchone())

    def test_iteration(self) -> None:
        cur = self.cur
        cur.execute(SIX)
        self.assertIs(iter(cur), cur)
        self.assertEqual(next(cur), (1, "r1"))
        self.assertEqual([row[0] for row in cur], [2, 3, 4, 5, 6])
        with self.assertRaises(StopIteration):
            next(cur)
        self.assertEqual(list(cur.execute(SIX))[5], (6, "r6"))
        self.assertEqual(self.conn.execute("select 7").fetchone(), (7,))

    def test_no_rows_still_has_a_description(self) -> None:
        cur = self.cur
        cur.execute("select 1 as a, 'x'::varchar(5) as b where false")
        description = cur.description
        assert description is not None
        self.assertEqual(
            [tuple(column) for column in description],
            [
                ("a", 23, None, 4, None, None, None),
                ("b", 1043, 5, None, None, None, None),
            ],
        )
        self.assertEqual(cur.rowcount, 0)
        self.assertEqual(cur.rownumber, 0)
        self.assertIsNone(cur.fetchone())
        self.assertEqual(cur.fetchmany(3), [])
        self.assertEqual(cur.fetchall(), [])
        self.assertEqual(list(cur), [])

    def test_returning_gives_rows_and_rowcount(self) -> None:
        cur = self.cur
        cur.execute("create table t (id int primary key, v text)")
        cur.execute("insert into t values (1, 'a'), (2, 'b') returning id, v")
        self.assertEqual(cur.rowcount, 2)
        self.assertEqual(cur.statusmessage, "INSERT 0 2")
        self.assertEqual(cur.fetchall(), [(1, "a"), (2, "b")])
        cur.execute("update t set v = v || '!' where id = 2 returning v")
        self.assertEqual(cur.rowcount, 1)
        self.assertEqual(cur.statusmessage, "UPDATE 1")
        self.assertEqual(cur.fetchone(), ("b!",))
        cur.execute("delete from t returning id")
        self.assertEqual(cur.rowcount, 2)
        self.assertEqual(cur.statusmessage, "DELETE 2")
        self.assertEqual(sorted(cur.fetchall()), [(1,), (2,)])
        cur.execute("delete from t returning id")
        self.assertEqual(cur.rowcount, 0)
        self.assertEqual(cur.fetchall(), [])
        self.assertIsNotNone(cur.description)

    def test_values_are_loaded(self) -> None:
        cur = self.cur
        cur.execute(
            "select 1::int8, 1.50::numeric, 'x'::text, null, true,"
            " '2020-01-02'::date, '\\x00ff'::bytea, array[1, 2], '1.2.3.4'::inet"
        )
        self.assertEqual(
            cur.fetchone(),
            (
                1, Decimal("1.50"), "x", None, True, dt.date(2020, 1, 2), b"\x00\xff",
                [1, 2], "1.2.3.4",
            ),
        )

    def test_scroll(self) -> None:
        cur = self.cur
        cur.execute(SIX)
        cur.scroll(2)
        self.assertEqual(cur.rownumber, 2)
        self.assertEqual(cur.fetchone(), (3, "r3"))
        cur.scroll(-3)
        self.assertEqual(cur.fetchone(), (1, "r1"))
        cur.scroll(0)
        self.assertEqual(cur.rownumber, 1)
        cur.scroll(5, "absolute")
        self.assertEqual(cur.fetchone(), (6, "r6"))
        cur.scroll(0, mode="absolute")
        self.assertEqual(cur.fetchone(), (1, "r1"))
        for value, mode in ((6, "absolute"), (-1, "absolute"), (5, "relative"),
                            (-2, "relative")):
            with self.assertRaises(IndexError) as caught:
                cur.scroll(value, mode)
            self.assertEqual(
                str(caught.exception),
                "the position is outside the result",
            )
        self.assertEqual(cur.rownumber, 1)
        with self.assertRaises(ValueError) as caught2:
            cur.scroll(1, "sideways")
        self.assertEqual(
            str(caught2.exception), "bad mode 'sideways': use 'relative' or 'absolute'"
        )
        cur.execute("select 1 where false")
        with self.assertRaises(IndexError):
            cur.scroll(0, "absolute")

    def test_row_factories(self) -> None:
        conn = self.conn
        cur = conn.cursor(row_factory=rows.dict_row)
        cur.execute("select 1 as a, 'x' as b")
        self.assertEqual(cur.fetchone(), {"a": 1, "b": "x"})
        cur.execute("select g as n from generate_series(1, 3) g")
        self.assertEqual(cur.fetchmany(2), [{"n": 1}, {"n": 2}])
        cur.row_factory = rows.namedtuple_row
        row = cur.fetchone()
        self.assertEqual((row.n, row._fields), (3, ("n",)))
        cur.execute("select 1 as a, 2 as a, 3")
        self.assertEqual(cur.fetchone()._fields, ("a", "_1", "_2"))
        conn.row_factory = rows.dict_row
        self.assertEqual(conn.execute("select 5 as five").fetchall(), [{"five": 5}])
        self.assertEqual(self.cur.execute("select 5").fetchall(), [(5,)])

    def test_errors(self) -> None:
        cur = self.cur
        calls = (
            cur.fetchone, cur.fetchmany, cur.fetchall, lambda: cur.scroll(0),
            lambda: next(cur),
        )
        for call in calls:
            with self.assertRaises(e.ProgrammingError) as caught:
                call()
            self.assertIs(type(caught.exception), e.ProgrammingError)
            self.assertEqual(str(caught.exception), NO_RESULT)
        self.assertIsNone(cur.rownumber)
        cur.execute("create table t (id int)")
        self.assertIsNone(cur.rownumber)
        for call in calls:
            with self.assertRaises(e.ProgrammingError) as caught:
                call()
            self.assertEqual(str(caught.exception), NO_ROWS)
        cur.execute("insert into t values (1)")
        with self.assertRaises(e.ProgrammingError):
            cur.fetchall()
        with self.assertRaises(e.DataError):
            cur.execute("select 1/0")
        with self.assertRaises(e.ProgrammingError) as caught:
            cur.fetchone()
        self.assertEqual(str(caught.exception), NO_RESULT)
        self.conn.rollback()
        cur.execute("select 1")
        cur.close()
        for call in calls:
            with self.assertRaises(e.InterfaceError) as caught2:
                call()
            self.assertEqual(str(caught2.exception), "the cursor is closed")
        self.assertIsNone(cur.rownumber)

    def test_rows_survive_the_end_of_the_transaction(self) -> None:
        cur = self.cur
        cur.execute(SIX)
        self.conn.commit()
        self.assertEqual(len(cur.fetchall()), 6)
        cur.execute(SIX)
        self.conn.rollback()
        retained = cur.fetchone()
        self.assertEqual(retained, (1, "r1"))
        cur.execute(SIX)
        self.assertEqual(retained, (1, "r1"))
        cur.execute(SIX)
        self.conn.close()
        self.assertEqual(cur.fetchone(), (1, "r1"))
        cur.close()
        self.assertEqual(retained, (1, "r1"))

    def test_large_result(self) -> None:
        cur = self.cur
        cur.execute("select g, md5(g::text) from generate_series(1, 20000) g")
        self.assertEqual(cur.rowcount, 20000)
        total = 0
        while True:
            chunk = cur.fetchmany(3000)
            if not chunk:
                break
            total += len(chunk)
        self.assertEqual(total, 20000)
        cur.scroll(19999, "absolute")
        self.assertEqual(cur.fetchone(), (20000, "d9798cdf31c02d86b8b81cc119d94836"))
