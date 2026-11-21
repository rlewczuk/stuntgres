"""Tests of nextset over the results of a multi-statement string."""
from __future__ import annotations

from stuntgres import errors as e
from stuntgres import rows
from tests.dbapi_util import ConnTestCase, status


class NextsetTest(ConnTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.conn = self.connect(autocommit=True)
        self.cur = self.conn.cursor()

    def test_three_queries(self) -> None:
        cur = self.cur
        cur.execute("select 1 as a; select 2 as b, 3 as c; select 'x' as d where false")
        self.assertEqual(cur.statusmessage, "SELECT 1")
        self.assertEqual(cur.rowcount, 1)
        description = cur.description
        assert description is not None
        self.assertEqual([column.name for column in description], ["a"])
        self.assertEqual(cur.fetchall(), [(1,)])
        self.assertIs(cur.nextset(), True)
        description = cur.description
        assert description is not None
        self.assertEqual([column.name for column in description], ["b", "c"])
        self.assertEqual(cur.rownumber, 0)
        self.assertEqual(cur.fetchone(), (2, 3))
        self.assertIs(cur.nextset(), True)
        self.assertEqual(cur.rowcount, 0)
        self.assertEqual(cur.statusmessage, "SELECT 0")
        description = cur.description
        assert description is not None
        self.assertEqual([column.name for column in description], ["d"])
        self.assertEqual(cur.fetchall(), [])
        self.assertIsNone(cur.nextset())
        self.assertIsNone(cur.nextset())
        self.assertEqual(cur.statusmessage, "SELECT 0")

    def test_single_statement(self) -> None:
        cur = self.cur
        self.assertIsNone(cur.nextset())
        cur.execute("select 1")
        self.assertIsNone(cur.nextset())
        self.assertEqual(cur.fetchone(), (1,))

    def test_moving_on_drops_unread_rows(self) -> None:
        cur = self.cur
        cur.execute("select g from generate_series(1, 5) g; select 'next'")
        self.assertEqual(cur.fetchone(), (1,))
        self.assertIs(cur.nextset(), True)
        self.assertEqual(cur.fetchall(), [("next",)])

    def test_statements_without_rows(self) -> None:
        cur = self.cur
        cur.execute(
            "create table m (id int primary key);"
            " insert into m values (1), (2);"
            " select count(*) from m;"
            " update m set id = id + 10;"
            " delete from m where id = 11 returning id"
        )
        seen = []
        while True:
            seen.append((cur.statusmessage, cur.rowcount, cur.description is not None))
            if not cur.nextset():
                break
        self.assertEqual(
            seen,
            [
                ("CREATE TABLE", -1, False),
                ("INSERT 0 2", 2, False),
                ("SELECT 1", 1, True),
                ("UPDATE 2", 2, False),
                ("DELETE 1", 1, True),
            ],
        )
        self.assertEqual(cur.fetchall(), [(11,)])

    def test_fetch_on_a_result_without_rows(self) -> None:
        cur = self.cur
        cur.execute("set search_path to public; select 1")
        with self.assertRaises(e.ProgrammingError) as caught:
            cur.fetchone()
        self.assertEqual(str(caught.exception), "the last statement returned no rows")
        self.assertIs(cur.nextset(), True)
        self.assertEqual(cur.fetchone(), (1,))

    def test_empty_statements_give_no_result(self) -> None:
        cur = self.cur
        cur.execute("select 1; ; select 2;")
        self.assertEqual(cur.fetchall(), [(1,)])
        self.assertIs(cur.nextset(), True)
        self.assertEqual(cur.fetchall(), [(2,)])
        self.assertIsNone(cur.nextset())

    def test_transaction_control_inside_the_string(self) -> None:
        conn, cur = self.conn, self.cur
        cur.execute("create table m (id int primary key)")
        cur.execute("begin; insert into m values (1); commit; select count(*) from m")
        tags = [cur.statusmessage]
        while cur.nextset():
            tags.append(cur.statusmessage)
        self.assertEqual(tags, ["BEGIN", "INSERT 0 1", "COMMIT", "SELECT 1"])
        self.assertEqual(cur.fetchone(), (1,))
        self.assertEqual(status(conn), "IDLE")
        cur.execute("begin; insert into m values (2)")
        self.assertEqual(status(conn), "INTRANS")
        conn.rollback()
        self.assertEqual(conn.execute("select count(*) from m").fetchone(), (1,))

    def test_implicit_transaction_of_the_string(self) -> None:
        conn = self.connect()
        cur = conn.cursor()
        cur.execute("create table m (id int); insert into m values (1); select 1")
        self.assertEqual(status(conn), "INTRANS")
        self.assertEqual(cur.statusmessage, "CREATE TABLE")
        conn.rollback()
        with self.assertRaises(e.ProgrammingError):
            cur.execute("select * from m")
        conn.rollback()

    def test_row_factory_and_loaders_per_result(self) -> None:
        cur = self.conn.cursor(row_factory=rows.dict_row)
        cur.execute("select 1 as a, 'x' as b; select now()::date = current_date as ok")
        self.assertEqual(cur.fetchall(), [{"a": 1, "b": "x"}])
        cur.nextset()
        self.assertEqual(cur.fetchall(), [{"ok": True}])

    def test_new_execute_starts_over(self) -> None:
        cur = self.cur
        cur.execute("select 1; select 2")
        cur.nextset()
        cur.execute("select 3")
        self.assertEqual(cur.fetchall(), [(3,)])
        self.assertIsNone(cur.nextset())

    def test_closed(self) -> None:
        cur = self.cur
        cur.execute("select 1; select 2")
        cur.close()
        with self.assertRaises(e.InterfaceError) as caught:
            cur.nextset()
        self.assertEqual(str(caught.exception), "the cursor is closed")

    def test_retained_latin1_after_connection_close(self) -> None:
        conn = self.connect(autocommit=True, client_encoding="LATIN1")
        cur = conn.cursor()
        cur.execute("select 1; select 'é'::text")
        self.assertEqual(cur.fetchone(), (1,))
        conn.close()
        self.assertIs(cur.nextset(), True)
        self.assertEqual(cur.fetchall(), [("é",)])
        self.assertIsNone(cur.nextset())
