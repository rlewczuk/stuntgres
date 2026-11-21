"""Tests of execute over the kinds of statements, errors and encodings."""
from __future__ import annotations

import os
import socket
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from stuntgres import rows
from tests import support
from tests.dbapi_util import ConnTestCase, status


class ExecuteTest(ConnTestCase):
    def test_command_tags_and_rowcount(self) -> None:
        conn = self.connect(autocommit=True)
        cur = conn.cursor()
        # statement, statusmessage, rowcount, has a description
        cases: list[tuple[str, str | None, int, bool]] = [
            ("create table t (id int primary key, v text)", "CREATE TABLE", -1, False),
            ("insert into t values (1, 'a')", "INSERT 0 1", 1, False),
            ("insert into t values (2, 'b'), (3, 'c'), (4, 'd')",
             "INSERT 0 3", 3, False),
            ("insert into t select g, 'g' from generate_series(5, 6) g",
             "INSERT 0 2", 2, False),
            ("insert into t values (1, 'x') on conflict do nothing",
             "INSERT 0 0", 0, False),
            ("select * from t where id < 3", "SELECT 2", 2, True),
            ("select * from t where false", "SELECT 0", 0, True),
            ("select", "SELECT 1", 1, True),
            ("values (1), (2)", "SELECT 2", 2, True),
            ("update t set v = 'z' where id > 4", "UPDATE 2", 2, False),
            ("update t set v = 'z' where false", "UPDATE 0", 0, False),
            ("delete from t where id = 6", "DELETE 1", 1, False),
            ("merge into t using (values (1, 'm'), (100, 'n')) s(id, v)"
             " on t.id = s.id when matched then update set v = s.v"
             " when not matched then insert values (s.id, s.v)", "MERGE 2", 2, False),
            ("begin", "BEGIN", -1, False),
            ("declare c cursor for select * from t order by id",
             "DECLARE CURSOR", -1, False),
            ("fetch 2 from c", "FETCH 2", 2, True),
            ("move 1 in c", "MOVE 1", 1, False),
            ("fetch all from c", "FETCH 3", 3, True),
            ("fetch 1 from c", "FETCH 0", 0, True),
            ("close c", "CLOSE CURSOR", -1, False),
            ("commit", "COMMIT", -1, False),
            ("start transaction", "START TRANSACTION", -1, False),
            ("rollback", "ROLLBACK", -1, False),
            ("create table t2 as select * from t", "SELECT 6", 6, False),
            ("select * into t3 from t where id < 4", "SELECT 3", 3, False),
            ("create table t4 as select * from t with no data",
             "CREATE TABLE AS", -1, False),
            ("alter table t add column w int", "ALTER TABLE", -1, False),
            ("create index on t (v)", "CREATE INDEX", -1, False),
            ("truncate t3", "TRUNCATE TABLE", -1, False),
            ("drop table t2", "DROP TABLE", -1, False),
            ("set search_path to public", "SET", -1, False),
            ("show search_path", "SHOW", 1, True),
            ("prepare ps as select $1::int", "PREPARE", -1, False),
            ("execute ps (5)", "SELECT 1", 1, True),
            ("deallocate ps", "DEALLOCATE", -1, False),
            ("listen ch", "LISTEN", -1, False),
            ("notify ch", "NOTIFY", -1, False),
            ("create function f() returns int language sql as 'select 7'",
             "CREATE FUNCTION", -1, False),
            ("select f()", "SELECT 1", 1, True),
            ("create procedure pr(inout x int) language plpgsql"
             " as $$ begin x := x + 1; end $$", "CREATE PROCEDURE", -1, False),
            ("call pr(1)", "CALL", 1, True),
            ("", None, -1, False),
            (";", None, -1, False),
            ("-- only a comment", None, -1, False),
        ]
        for sql, tag, rowcount, described in cases:
            cur.execute(sql)
            self.assertEqual(cur.statusmessage, tag, sql)
            self.assertEqual(cur.rowcount, rowcount, sql)
            self.assertEqual(cur.description is not None, described, sql)
        self.assertEqual(cur.execute("call pr(1)").fetchall(), [(2,)])
        self.assertEqual(cur.execute("select").fetchall(), [()])
        self.assertEqual(cur.description, [])

    def test_column_names_of_casts(self) -> None:
        cur = self.connect().cursor()
        cur.execute(
            "select '1'::int4, 'a'::char(5), '{1}'::int4[], '{a}'::varchar(10)[],"
            " cast('{1.5}' as numeric(10,2)[]), array[1]::int8[], array[1, 2]"
        )
        description = cur.description
        assert description is not None
        self.assertEqual(
            [(column.name, column.type_code) for column in description],
            [
                ("int4", 23), ("bpchar", 1042), ("int4", 1007), ("varchar", 1015),
                ("numeric", 1231), ("array", 1016), ("array", 1007),
            ],
        )

    def test_an_error_in_a_multi_statement_string(self) -> None:
        conn = self.connect(autocommit=True)
        cur = conn.cursor()
        cur.execute("create table m (id int primary key)")
        for sql in (
            "select 1/0; insert into m values (1); select 2",
            "insert into m values (1); select 1/0; insert into m values (2)",
            "insert into m values (1); select 2; select 1/0",
        ):
            with self.assertRaises(e.DataError) as caught:
                cur.execute(sql)
            self.assertEqual(type(caught.exception).__name__, "DivisionByZero", sql)
            self.assertIsNone(cur.pgresult)
            self.assertEqual(status(conn), "IDLE")
            self.assertEqual(conn.execute("select count(*) from m").fetchone(), (0,))
        with self.assertRaises(e.ProgrammingError) as caught2:
            cur.execute("insert into m values (1); selec 2")
        self.assertEqual(type(caught2.exception).__name__, "SyntaxError")
        self.assertEqual(conn.execute("select count(*) from m").fetchone(), (0,))
        with self.assertRaises(e.DataError):
            cur.execute("insert into m values (1); commit; select 1/0")
        self.assertEqual(conn.execute("select count(*) from m").fetchone(), (1,))

    def test_several_statements_need_no_parameters(self) -> None:
        cur = self.connect(autocommit=True).cursor()
        with self.assertRaises(e.ProgrammingError) as caught:
            cur.execute("select 1; select 2", ())
        self.assertEqual(type(caught.exception).__name__, "SyntaxError")
        self.assertEqual(caught.exception.sqlstate, "42601")
        self.assertEqual(
            str(caught.exception),
            "cannot insert multiple commands into a prepared statement",
        )

    def test_error_then_recovery_in_a_transaction(self) -> None:
        conn = self.connect()
        cur = conn.cursor()
        cur.execute("create table t (id int primary key)")
        conn.commit()
        cur.execute("insert into t values (1)")
        with self.assertRaises(e.IntegrityError) as caught:
            cur.execute("insert into t values (1)")
        self.assertEqual(type(caught.exception).__name__, "UniqueViolation")
        self.assertEqual(caught.exception.diag.constraint_name, "t_pkey")
        with self.assertRaises(e.InternalError):
            cur.execute("select 1")
        conn.rollback()
        self.assertEqual(cur.execute("select count(*) from t").fetchone(), (0,))

    def test_two_connections(self) -> None:
        first, second = self.connect(), self.connect(autocommit=True)
        first.execute("create table t (id int)")
        first.commit()
        first.execute("insert into t values (1)")
        self.assertEqual(second.execute("select count(*) from t").fetchone(), (0,))
        first.commit()
        self.assertEqual(second.execute("select count(*) from t").fetchone(), (1,))
        first.execute("insert into t values (2)")
        first.close()
        self.assertEqual(second.execute("select count(*) from t").fetchone(), (1,))

    def test_session_ended_by_the_server(self) -> None:
        conn = self.connect(autocommit=True)
        other = self.connect(autocommit=True)
        pid = conn.info.backend_pid
        other.execute("select pg_terminate_backend(%s)", (pid,))
        support.wait_readable(conn.fileno())
        self.assertIs(conn.closed, False)
        with self.assertRaises(e.OperationalError) as caught:
            conn.execute("select 1")
        self.assertIn(
            "terminating connection due to administrator command",
            str(caught.exception),
        )
        self.assertIs(conn.closed, True)
        self.assertIs(conn.broken, True)
        self.assertIs(conn.lock.locked(), False)
        for call in (lambda: conn.execute("select 1"), conn.commit, conn.rollback):
            with self.assertRaises(e.OperationalError) as caught:
                call()
            self.assertEqual(str(caught.exception), "the connection is lost")
        conn.close()
        self.assertIs(conn.broken, False)
        self.assertEqual(other.execute("select 1").fetchone(), (1,))

    @support.only_modes("oracle", "server")
    def test_lost_connection(self) -> None:
        conn = self.connect()
        cur = conn.execute("select 1")
        peer = socket.socket(fileno=os.dup(conn.fileno()))
        peer.shutdown(socket.SHUT_RDWR)
        peer.close()
        with self.assertRaises(e.OperationalError) as caught:
            cur.execute("select 2")
        self.assertIs(type(caught.exception), e.OperationalError)
        self.assertIsNone(caught.exception.sqlstate)
        self.assertIn(
            "server closed the connection unexpectedly", str(caught.exception)
        )
        self.assertIs(conn.broken, True)
        self.assertIsNone(cur.pgresult)
        for call in (conn.commit, lambda: cur.execute("select 3")):
            with self.assertRaises(e.OperationalError) as caught:
                call()
            self.assertEqual(str(caught.exception), "the connection is lost")
        self.assertIs(conn.lock.locked(), False)

    def test_copy_is_refused(self) -> None:
        conn = self.connect(autocommit=True)
        cur = conn.cursor()
        cur.execute("create table t (id int)")
        for sql in ("copy t to stdout", "copy t from stdin"):
            with self.assertRaises(e.ProgrammingError) as caught:
                cur.execute(sql)
            self.assertEqual(
                str(caught.exception),
                "COPY cannot be run with execute() or executemany()",
            )
            self.assertIsNone(cur.pgresult)
            self.assertEqual(status(conn), "IDLE")
        self.assertEqual(cur.execute("select count(*) from t").fetchone(), (0,))

    def test_client_encodings(self) -> None:
        conn = self.connect(autocommit=True)
        cur = conn.cursor()
        cur.execute("set client_encoding to latin1")
        cur.execute(
            "select %s, length(%s), '\u00e9' as \"n\u00e9\"",
            ("\u00e9", "\u00e9"),
        )
        self.assertEqual(cur.fetchone(), ("\u00e9", 1, "\u00e9"))
        description = cur.description
        assert description is not None
        self.assertEqual(description[2].name, "n\u00e9")
        with self.assertRaises(UnicodeEncodeError):
            cur.execute("select %s", ("\u017c",))
        with self.assertRaises(e.ProgrammingError) as caught:
            cur.execute('select * from "t\u00e9"')
        self.assertEqual(
            caught.exception.diag.message_primary, 'relation "t\u00e9" does not exist'
        )
        cur.execute("set client_encoding to win1250")
        self.assertEqual(cur.execute("select %s", ("\u017c",)).fetchone(), ("\u017c",))

    def test_sql_ascii(self) -> None:
        conn = self.connect(autocommit=True, client_encoding="sql_ascii")
        self.assertEqual(conn.info.encoding, "ascii")
        cur = conn.cursor()
        self.assertEqual(
            cur.execute("select 'abc', %s", ("def",)).fetchone(),
            ("abc", "def"),
        )
        with self.assertRaises(UnicodeEncodeError):
            cur.execute("select %s", ("\u00e9",))
        with self.assertRaises(UnicodeEncodeError):
            cur.execute("select '\u00e9'")
        with self.assertRaises(UnicodeDecodeError):
            cur.execute("select chr(233)").fetchone()
        self.assertEqual(
            cur.execute(b"select '\xc3\xa9'::bytea").fetchone(), (b"\xc3\xa9",)
        )
        self.assertEqual(status(conn), "IDLE")

    def test_encoding_without_codec(self) -> None:
        conn = self.connect(autocommit=True)
        cur = conn.cursor()
        cur.execute("set client_encoding to 'EUC_TW'")
        other = conn.cursor()
        calls: list[Any] = [
            lambda: cur.execute("select 1"), lambda: other.execute("select 1"),
            conn.commit, conn.rollback,
        ]
        for call in calls:
            with self.assertRaises(e.NotSupportedError) as caught:
                call()
            self.assertEqual(
                str(caught.exception), "client encoding EUC_TW has no Python codec"
            )
        conn.close()
        self.assertIs(conn.closed, True)

    def test_parameters(self) -> None:
        cur = self.connect().cursor()
        cur.execute("select %s::int, %s, %s::text", (7, "it's", None))
        self.assertEqual(cur.fetchall(), [(7, "it's", None)])
        cur.execute("select %(a)s::int + %(b)s::int, %(a)s::int", {"a": 1, "b": 2})
        self.assertEqual(cur.fetchall(), [(3, 1)])
        cur.execute("select '100%'")
        self.assertEqual(cur.fetchall(), [("100%",)])
        cur.execute("select '100%%', %s::int", (1,))
        self.assertEqual(cur.fetchall(), [("100%", 1)])
        cur.execute(b"select 5")
        self.assertEqual(cur.fetchall(), [(5,)])

    def test_conversion_errors_send_nothing(self) -> None:
        conn = self.connect()
        cur = conn.cursor()
        with self.assertRaises(e.ProgrammingError) as caught:
            cur.execute("select %s, %s", (1,))
        self.assertEqual(
            str(caught.exception),
            "the query has 2 placeholders but 1 parameters were passed",
        )
        with self.assertRaises(e.ProgrammingError) as caught:
            cur.execute("select %s", (object(),))
        self.assertEqual(
            str(caught.exception), "cannot adapt type 'object' as a query parameter"
        )
        with self.assertRaises(TypeError):
            cur.execute(5)  # type: ignore[arg-type]
        self.assertEqual(status(conn), "IDLE")

    def test_cursors_share_the_transaction(self) -> None:
        conn = self.connect()
        first, second = conn.cursor(), conn.cursor()
        first.execute("create table t (id int)")
        first.execute("insert into t values (1)")
        second.execute("select count(*) from t")
        self.assertEqual(second.fetchall(), [(1,)])
        conn.rollback()
        with self.assertRaises(e.ProgrammingError):
            second.execute("select count(*) from t")

    def test_row_factory(self) -> None:
        conn = self.connect(row_factory=rows.dict_row)
        cur = conn.cursor()
        self.assertIs(cur.row_factory, rows.dict_row)
        self.assertIs(
            conn.cursor(row_factory=rows.tuple_row).row_factory,
            rows.tuple_row,
        )
        cur.execute("select g as a from generate_series(1, 3) g")
        self.assertEqual(cur.fetchone(), {"a": 1})
        cur.row_factory = rows.tuple_row
        self.assertIsNone(cur._make_row)
        self.assertEqual(cur.fetchone(), (2,))
        cur.row_factory = rows.namedtuple_row
        self.assertEqual(cur.fetchone().a, 3)

    def test_adapters_registered_on_the_cursor(self) -> None:
        class Upper(adapt.Loader):
            def load(self, data: bytes) -> Any:
                return data.decode().upper()

        conn = self.connect()
        cur = conn.cursor()
        cur.adapters.register_loader(25, Upper)
        cur.execute("select 'abc'::text")
        self.assertEqual(cur.fetchall(), [("ABC",)])
        other = conn.cursor().execute("select 'abc'::text")
        self.assertEqual(other.fetchall(), [("abc",)])

    def test_previous_result_is_released(self) -> None:
        cur = self.connect().cursor()
        cur.execute("select 1")
        first = cur.pgresult
        assert first is not None
        cur.execute("select 2")
        self.assertIsNone(first.pgresult_ptr)
        second = cur.pgresult
        assert second is not None
        cur.close()
        self.assertIsNone(second.pgresult_ptr)

    def test_closed_connection(self) -> None:
        conn = self.connect()
        cur = conn.cursor()
        conn.close()
        with self.assertRaises(e.OperationalError) as caught:
            cur.execute("select 1")
        self.assertEqual(str(caught.exception), "the connection is closed")
        with self.assertRaises(e.OperationalError):
            conn.execute("select 1")