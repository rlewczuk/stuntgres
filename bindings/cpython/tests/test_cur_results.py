"""Tests of the result check a cursor applies before it shows results."""
from __future__ import annotations

from typing import Any

from stuntgres import errors as e
from stuntgres import generators, pq, waiting
from stuntgres._cur_results import check_results
from tests import support

IDLE = pq.TransactionStatus.IDLE


class FakeResult:
    def __init__(self, status: int) -> None:
        self.status = status
        self.cleared = False

    def clear(self) -> None:
        self.cleared = True


class CheckResultsTest(support.DatabaseTestCase):
    def setUp(self) -> None:
        super().setUp()
        gen = generators.connect(self.conninfo.encode())
        self.pgconn = waiting.wait_conn(gen, timeout=10)
        self.addCleanup(self.pgconn.finish)

    def results(self, sql: str) -> list[Any]:
        self.pgconn.send_query(sql.encode())
        gen = generators.execute(self.pgconn)
        return waiting.wait(gen, self.pgconn.socket, timeout=10)

    def check(self, results: list[Any]) -> None:
        waiting.wait(
            check_results(self.pgconn, results),
            self.pgconn.socket,
            timeout=30,
        )

    def test_finished_statements_pass(self) -> None:
        results = self.results("select 1; create table t (id int); ; select 2")
        self.check(results)
        self.assertEqual([r.status for r in results], [2, 1, 2])
        self.assertEqual(results[2].get_rows(0, 1), [(b"2",)])
        empty = self.results("")
        self.check(empty)
        self.assertEqual([r.status for r in empty], [pq.ExecStatus.EMPTY_QUERY])

    def test_an_error_releases_every_result(self) -> None:
        results = self.results("select 1; select 1/0; select 2")
        self.assertEqual([r.status for r in results], [2, 7])
        with self.assertRaises(e.DataError) as caught:
            self.check(results)
        self.assertEqual(type(caught.exception).__name__, "DivisionByZero")
        self.assertEqual(str(caught.exception), "division by zero")
        self.assertEqual([r.pgresult_ptr for r in results], [None, None])
        self.assertEqual(self.pgconn.transaction_status, IDLE)

    def test_no_result(self) -> None:
        with self.assertRaises(e.InternalError) as caught:
            self.check([])
        self.assertEqual(str(caught.exception), "the statement returned no result")

    def test_unexpected_status(self) -> None:
        fakes = [FakeResult(pq.ExecStatus.TUPLES_OK), FakeResult(9), FakeResult(2)]
        with self.assertRaises(e.InternalError) as caught:
            self.check(fakes)
        self.assertEqual(
            str(caught.exception), "unexpected result status SINGLE_TUPLE"
        )
        self.assertEqual([fake.cleared for fake in fakes], [True, True, True])

    def copy_is_refused(self, sql: str) -> None:
        results = self.results(sql)
        with self.assertRaises(e.ProgrammingError) as caught:
            self.check(results)
        self.assertIs(type(caught.exception), e.ProgrammingError)
        self.assertEqual(
            str(caught.exception), "COPY cannot be run with execute() or executemany()"
        )
        self.assertEqual([r.pgresult_ptr for r in results], [None] * len(results))
        self.assertEqual(self.pgconn.transaction_status, IDLE)
        self.assertEqual(self.results("select 5")[0].get_rows(0, 1), [(b"5",)])

    def test_copy_out_is_abandoned(self) -> None:
        self.copy_is_refused("copy (select 1) to stdout")

    def test_large_copy_out_is_abandoned(self) -> None:
        self.copy_is_refused(
            "copy (select g, repeat('x', 100) from generate_series(1, 100000) g)"
            " to stdout"
        )

    def test_copy_in_is_abandoned(self) -> None:
        self.check(self.results("create table t (id int)"))
        self.copy_is_refused("copy t from stdin")
        self.assertEqual(
            self.results("select count(*) from t")[0].get_rows(0, 1), [(b"0",)]
        )

    def test_copy_among_other_statements(self) -> None:
        self.copy_is_refused(
            "select 1; copy (select 1) to stdout; copy (select 2) to stdout; select 3"
        )
