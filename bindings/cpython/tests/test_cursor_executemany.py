"""Tests of executemany."""
from __future__ import annotations

from typing import Any, Iterator

from stuntgres import errors as e
from tests.dbapi_util import ConnTestCase, status

NO_RESULT = "no result available: execute a statement first"


class ExecutemanyTest(ConnTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.conn = self.connect()
        self.cur = self.conn.cursor()
        self.cur.execute("create table t (id int primary key, v text)")
        self.conn.commit()

    def all_rows(self) -> list[Any]:
        return self.conn.execute("select id, v from t order by id").fetchall()

    def test_insert(self) -> None:
        cur = self.cur
        result = cur.executemany(
            "insert into t values (%s, %s)", [(1, "a"), (2, "b"), (3, None)]
        )
        self.assertIsNone(result)
        self.assertEqual(cur.rowcount, 3)
        self.assertIsNone(cur.description)
        self.assertIsNone(cur.pgresult)
        self.assertIsNone(cur.statusmessage)
        self.assertEqual(status(self.conn), "INTRANS")
        with self.assertRaises(e.ProgrammingError) as caught:
            cur.fetchone()
        self.assertEqual(str(caught.exception), NO_RESULT)
        self.assertEqual(self.all_rows(), [(1, "a"), (2, "b"), (3, None)])

    def test_named_parameters_and_generators(self) -> None:
        cur = self.cur

        def params() -> Iterator[dict[str, Any]]:
            for number in range(1, 5):
                yield {"id": number, "v": "v%d" % number}

        cur.executemany("insert into t values (%(id)s, %(v)s)", params())
        self.assertEqual(cur.rowcount, 4)
        self.assertEqual(self.all_rows()[3], (4, "v4"))

    def test_rowcount_is_the_sum(self) -> None:
        cur = self.cur
        cur.executemany("insert into t values (%s, 'x')", [(n,) for n in range(1, 7)])
        cur.executemany("update t set v = 'y' where id <= %s", [(1,), (3,), (0,)])
        self.assertEqual(cur.rowcount, 4)
        cur.executemany("delete from t where id > %s", [(4,), (4,)])
        self.assertEqual(cur.rowcount, 2)
        cur.executemany("select %s::int", [(1,), (2,)])
        self.assertEqual(cur.rowcount, 2)
        self.assertIsNone(cur.pgresult)

    def test_no_parameter_sets(self) -> None:
        cur = self.cur
        cur.execute("select 1")
        cur.executemany("insert into t values (%s, %s)", [])
        self.assertEqual(cur.rowcount, 0)
        self.assertIsNone(cur.pgresult)
        self.assertEqual(status(self.conn), "INTRANS")
        self.conn.rollback()
        cur.executemany("insert into t values (%s, %s)", [], returning=True)
        self.assertEqual(cur.rowcount, 0)
        self.assertEqual(status(self.conn), "IDLE")

    def test_returning(self) -> None:
        cur = self.cur
        cur.executemany(
            "insert into t values (%s, %s) returning id, v",
            [(1, "a"), (2, "b"), (3, "c")],
            returning=True,
        )
        self.assertEqual(cur.rowcount, 1)
        self.assertEqual(cur.statusmessage, "INSERT 0 1")
        description = cur.description
        assert description is not None
        self.assertEqual([column.name for column in description], ["id", "v"])
        self.assertEqual(cur.fetchall(), [(1, "a")])
        self.assertIs(cur.nextset(), True)
        self.assertEqual(cur.fetchone(), (2, "b"))
        self.assertIs(cur.nextset(), True)
        self.assertEqual(cur.fetchall(), [(3, "c")])
        self.assertIsNone(cur.nextset())
        self.assertEqual(cur.fetchall(), [])

    def test_returning_without_rows(self) -> None:
        cur = self.cur
        cur.executemany(
            "insert into t values (%s, 'x')", [(1,), (2,)], returning=True
        )
        self.assertEqual(cur.rowcount, 1)
        self.assertIsNone(cur.description)
        self.assertIs(cur.nextset(), True)
        self.assertIsNone(cur.nextset())
        self.assertEqual(self.all_rows(), [(1, "x"), (2, "x")])

    def test_error_in_a_later_set(self) -> None:
        conn, cur = self.conn, self.cur
        with self.assertRaises(e.IntegrityError) as caught:
            cur.executemany(
                "insert into t values (%s, 'x') returning id",
                [(1,), (2,), (1,), (3,)],
                returning=True,
            )
        self.assertEqual(type(caught.exception).__name__, "UniqueViolation")
        self.assertIsNone(cur.pgresult)
        self.assertEqual(cur.rowcount, -1)
        self.assertEqual(status(conn), "INERROR")
        self.assertIs(conn.lock.locked(), False)
        conn.rollback()
        self.assertEqual(self.all_rows(), [])

    def test_autocommit_keeps_the_sets_before_the_error(self) -> None:
        conn = self.connect(autocommit=True)
        with self.assertRaises(e.IntegrityError):
            conn.cursor().executemany(
                "insert into t values (%s, 'x')", [(1,), (2,), (1,), (3,)]
            )
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(self.all_rows(), [(1, "x"), (2, "x")])

    def test_bad_parameter_set(self) -> None:
        conn, cur = self.conn, self.cur
        with self.assertRaises(e.ProgrammingError) as caught:
            cur.executemany("insert into t values (%s, %s)", [(1, "a"), (2,)])
        self.assertEqual(
            str(caught.exception),
            "the query has 2 placeholders but 1 parameters were passed",
        )
        self.assertEqual(status(conn), "INTRANS")
        self.assertEqual(self.all_rows(), [(1, "a")])

    def test_closed(self) -> None:
        self.cur.close()
        with self.assertRaises(e.InterfaceError) as caught:
            self.cur.executemany("select %s", [(1,)])
        self.assertEqual(str(caught.exception), "the cursor is closed")
        cur = self.conn.cursor()
        self.conn.close()
        with self.assertRaises(e.OperationalError) as caught2:
            cur.executemany("select %s", [(1,)])
        self.assertEqual(str(caught2.exception), "the connection is closed")
