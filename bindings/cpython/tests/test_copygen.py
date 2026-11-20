"""Tests of the COPY generators."""
from __future__ import annotations

from typing import Any

from stuntgres import _copygen, generators, pq
from tests import support

ES = pq.ExecStatus
TS = pq.TransactionStatus


class CopyGenTest(support.DatabaseTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.conn = pq.PGconn.connect(self.conninfo.encode())
        self.addCleanup(self.conn.finish)
        self.conn.nonblocking = 1
        self.command("create table t (a int4, b text)")

    def run_gen(self, gen: Any) -> Any:
        return support.run_gen(gen, self.conn.socket, 30.0)

    def command(self, sql: str) -> list[Any]:
        self.conn.send_query(sql.encode())
        return self.statuses(self.run_gen(generators.execute(self.conn)))

    def start(self, sql: str) -> int:
        self.conn.send_query_params(sql.encode(), [], None)
        results = self.run_gen(generators.execute(self.conn))
        self.assertEqual(len(results), 1)
        return int(results[0].status)

    def statuses(self, results: list[Any]) -> list[Any]:
        return [
            (
                ES(r.status).name,
                r.error_field(pq.DiagnosticField.SQLSTATE) or r.command_status,
            )
            for r in results
        ]

    def read_all(self) -> tuple[list[bytes], list[Any]]:
        rows: list[bytes] = []
        while True:
            item = self.run_gen(_copygen.copy_read(self.conn))
            if not isinstance(item, bytes):
                return rows, self.statuses(item)
            rows.append(item)

    def count(self) -> bytes:
        self.conn.send_query(b"select count(*) from t")
        results = self.run_gen(generators.execute(self.conn))
        value: bytes = results[0].get_value(0, 0)
        return value

    def test_copy_in(self) -> None:
        conn = self.conn
        self.assertEqual(self.start("copy t from stdin"), ES.COPY_IN)
        self.assertEqual(conn.transaction_status, TS.ACTIVE)
        self.assertIsNone(self.run_gen(_copygen.copy_write(conn, b"1\tone\n2\ttw")))
        self.run_gen(_copygen.copy_write(conn, b"o\n3\t\\N\n"))
        results = self.run_gen(_copygen.copy_end(conn))
        self.assertEqual(self.statuses(results), [("COMMAND_OK", b"COPY 3")])
        self.assertEqual(results[0].command_tuples, 3)
        self.assertEqual(conn.transaction_status, TS.IDLE)
        self.assertEqual(self.count(), b"3")

    def test_copy_out(self) -> None:
        self.command("insert into t values (1, 'one'), (2, 'two'), (3, NULL)")
        self.assertEqual(self.start("copy t to stdout"), ES.COPY_OUT)
        rows, end = self.read_all()
        self.assertEqual(rows, [b"1\tone\n", b"2\ttwo\n", b"3\t\\N\n"])
        self.assertEqual(end, [("COMMAND_OK", b"COPY 3")])
        self.assertEqual(self.conn.transaction_status, TS.IDLE)

    def test_server_error_during_copy_in(self) -> None:
        conn = self.conn
        self.start("copy t from stdin")
        self.run_gen(_copygen.copy_write(conn, b"5\tfive\nx\tbad\n"))
        self.run_gen(_copygen.copy_write(conn, b"6\tsix\n"))
        results = self.run_gen(_copygen.copy_end(conn))
        self.assertEqual(self.statuses(results), [("FATAL_ERROR", b"22P02")])
        self.assertEqual(conn.transaction_status, TS.IDLE)
        self.assertEqual(self.count(), b"0")

    def test_server_error_during_copy_out(self) -> None:
        self.start("copy (select 10/(3-g) from generate_series(1,5) g) to stdout")
        rows, end = self.read_all()
        self.assertEqual(rows, [b"5\n", b"10\n"])
        self.assertEqual(end, [("FATAL_ERROR", b"22012")])

    def test_abort_by_the_client(self) -> None:
        conn = self.conn
        self.start("copy t from stdin")
        self.run_gen(_copygen.copy_write(conn, b"7\tseven\n"))
        results = self.run_gen(_copygen.copy_end(conn, b"stop it"))
        self.assertEqual(self.statuses(results), [("FATAL_ERROR", b"57014")])
        self.assertEqual(
            results[0].error_field(pq.DiagnosticField.MESSAGE_PRIMARY),
            b"COPY from stdin failed: stop it",
        )
        self.assertEqual(self.count(), b"0")

    def test_cancel_during_copy_out(self) -> None:
        conn = self.conn
        self.start("copy (select g from generate_series(1,5000000) g) to stdout")
        first = [self.run_gen(_copygen.copy_read(conn)) for _ in range(3)]
        self.assertEqual(first, [b"1\n", b"2\n", b"3\n"])
        cancel = conn.get_cancel()
        cancel.cancel()
        cancel.free()
        rows, end = self.read_all()
        self.assertLess(len(rows), 4999997)
        self.assertEqual(end, [("FATAL_ERROR", b"57014")])
        self.assertEqual(self.command("select 1"), [("TUPLES_OK", b"SELECT 1")])

    def test_large_copy_in(self) -> None:
        conn = self.conn
        self.start("copy t from stdin")
        block = b"".join(b"%d\t%s\n" % (i, b"x" * 200) for i in range(5000))
        for _ in range(20):
            self.run_gen(_copygen.copy_write(conn, block))
        results = self.run_gen(_copygen.copy_end(conn))
        self.assertEqual(self.statuses(results), [("COMMAND_OK", b"COPY 100000")])

    def test_copy_in_a_multi_statement_string(self) -> None:
        conn = self.conn
        self.command("insert into t values (1, 'one')")
        conn.send_query(b"select 1; copy t to stdout; copy t from stdin; select 2")
        results = self.run_gen(generators.execute(conn))
        self.assertEqual(
            self.statuses(results), [("TUPLES_OK", b"SELECT 1"), ("COPY_OUT", b"")]
        )
        rows, end = self.read_all()
        self.assertEqual(rows, [b"1\tone\n"])
        self.assertEqual(end, [("COMMAND_OK", b"COPY 1"), ("COPY_IN", b"")])
        results = self.run_gen(_copygen.copy_end(conn))
        self.assertEqual(
            self.statuses(results),
            [("COMMAND_OK", b"COPY 0"), ("TUPLES_OK", b"SELECT 1")],
        )

    def test_a_fake_connection_that_asks_to_wait(self) -> None:
        events: list[Any] = []

        class Fake:
            def __init__(self) -> None:
                self.puts = [0, 0, 1]
                self.ends = [0, 1]
                self.flushes = [1, 0, 0]

            def put_copy_data(self, data: bytes) -> int:
                events.append(("put", data))
                return self.puts.pop(0)

            def put_copy_end(self, error: Any = None) -> int:
                events.append(("end", error))
                return self.ends.pop(0)

            def flush(self) -> int:
                events.append("flush")
                return self.flushes.pop(0)

            def consume_input(self) -> None:
                events.append("consume")

            def is_busy(self) -> int:
                return 0

            def notifies(self) -> None:
                return None

            def get_result(self) -> None:
                return None

        fake: Any = Fake()
        gen = _copygen.copy_write(fake, b"data")
        self.assertEqual(next(gen), 3)          # put returned 0: wait RW
        self.assertEqual(gen.send(0), 3)        # nothing ready: wait again
        self.assertEqual(gen.send(2), 3)        # writable: put again, 0 again
        self.assertEqual(gen.send(3), 3)        # readable too: consume, put ok, flush 1
        with self.assertRaises(StopIteration):
            gen.send(2)                         # writable: flush returns 0
        self.assertEqual(
            events,
            [("put", b"data"), ("put", b"data"), "consume", ("put", b"data"),
             "flush", "flush"],
        )
        del events[:]
        gen = _copygen.copy_end(fake, b"why")
        self.assertEqual(next(gen), 3)
        with self.assertRaises(StopIteration) as stop:
            gen.send(2)
        self.assertEqual(stop.exception.value, [])
        self.assertEqual(events, [("end", b"why"), ("end", b"why"), "flush"])
