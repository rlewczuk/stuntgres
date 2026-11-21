"""Tests of the two-phase commit methods of Connection and AsyncConnection."""
from __future__ import annotations

import datetime
from typing import Any

import stuntgres
from stuntgres import errors as e
from stuntgres._xid import Xid
from tests import support
from tests.dbapi_util import ConnTestCase, run, status
from tests.dbapi_util_async import AsyncConnTestCase, arun, astatus


class TpcTest(ConnTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.conn = self.connect()
        run(self.conn, "create table t (a int4)")
        self.conn.commit()
        self.dbname = support.conninfo_dict(self.conninfo)["dbname"]
        self.gtrid = support.unique_name("tpc")

    def xid(self, bqual: str = "b") -> Xid:
        return self.conn.xid(42, self.gtrid, bqual)

    def mine(self, conn: Any = None) -> list[Xid]:
        found = (conn or self.conn).tpc_recover()
        return [x for x in found if x.gtrid == self.gtrid or self.gtrid in x.gtrid]

    def count(self) -> bytes | None:
        other = self.connect(autocommit=True)
        try:
            return run(other, "select count(*) from t")[0][0]
        finally:
            other.close()

    def test_names(self) -> None:
        self.assertIs(stuntgres.Xid, Xid)
        xid = self.conn.xid(42, "g", "b")
        self.assertIs(type(xid), Xid)
        self.assertEqual(tuple(xid), (42, "g", "b"))
        with self.assertRaises(ValueError):
            self.conn.xid(-1, "g", "b")

    def test_prepare_and_commit(self) -> None:
        conn = self.conn
        xid = self.xid()
        self.assertIsNone(conn.tpc_begin(xid))
        self.assertEqual(status(conn), "INTRANS")
        self.assertEqual(conn._tpc, (xid, False))
        run(conn, "insert into t values (1)")
        self.assertIsNone(conn.tpc_prepare())
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(conn._tpc, (xid, True))
        self.assertEqual(self.count(), b"0")
        found = self.mine()
        self.assertEqual(found, [xid])
        self.assertEqual(tuple(found[0]), (42, self.gtrid, "b"))
        self.assertIsInstance(found[0].prepared, datetime.datetime)
        assert found[0].prepared is not None
        self.assertIsNotNone(found[0].prepared.tzinfo)
        self.assertEqual(found[0].owner, support.conninfo_dict(self.conninfo)["user"])
        self.assertEqual(found[0].database, self.dbname)
        self.assertEqual(status(conn), "IDLE")
        self.assertIsNone(conn.tpc_commit())
        self.assertIsNone(conn._tpc)
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(self.count(), b"1")
        self.assertEqual(self.mine(), [])

    def test_prepare_and_rollback(self) -> None:
        conn = self.conn
        conn.tpc_begin(self.xid())
        run(conn, "insert into t values (1)")
        conn.tpc_prepare()
        self.assertIsNone(conn.tpc_rollback())
        self.assertIsNone(conn._tpc)
        self.assertEqual(self.count(), b"0")
        self.assertEqual(self.mine(), [])

    def test_one_phase(self) -> None:
        conn = self.conn
        conn.tpc_begin(self.xid())
        run(conn, "insert into t values (1)")
        conn.tpc_commit()
        self.assertEqual((status(conn), conn._tpc), ("IDLE", None))
        self.assertEqual(self.count(), b"1")
        conn.tpc_begin(self.xid())
        run(conn, "insert into t values (2)")
        conn.tpc_rollback()
        self.assertEqual((status(conn), conn._tpc), ("IDLE", None))
        self.assertEqual(self.count(), b"1")
        self.assertEqual(self.mine(), [])

    def test_recover_and_finish_from_another_connection(self) -> None:
        conn = self.conn
        for bqual in ("one", "two"):
            conn.tpc_begin(self.xid(bqual))
            run(conn, "insert into t values (1)")
            conn.tpc_prepare()
            conn._tpc = None  # as if the connection had been lost after the prepare
        other = self.connect()
        found = sorted(self.mine(other), key=lambda x: str(x.bqual))
        self.assertEqual([x.bqual for x in found], ["one", "two"])
        self.assertEqual(status(other), "IDLE")
        self.assertIsNone(other.tpc_commit(found[0]))
        self.assertIsNone(other.tpc_rollback(str(found[1])))
        self.assertEqual(status(other), "IDLE")
        self.assertEqual(self.count(), b"1")
        self.assertEqual(self.mine(other), [])

    def test_an_identifier_that_is_plain_text(self) -> None:
        conn = self.conn
        name = self.gtrid + " it's \\ odd"
        conn.tpc_begin(name)
        self.assertEqual(tuple(conn._tpc[0]), (None, name, None))
        conn.tpc_prepare()
        found = self.mine()
        self.assertEqual([tuple(x) for x in found], [(None, name, None)])
        conn.tpc_rollback()
        self.assertEqual(self.mine(), [])

    def test_state_rules(self) -> None:
        conn = self.conn
        xid = self.xid()
        for call, text in [
            (conn.tpc_prepare, "tpc_prepare() must follow tpc_begin()"),
            (conn.tpc_commit, "tpc_commit() without an xid must follow tpc_begin()"),
            (conn.tpc_rollback,
             "tpc_rollback() without an xid must follow tpc_begin()"),
        ]:
            with self.assertRaises(e.ProgrammingError) as caught:
                call()
            self.assertEqual(str(caught.exception), text)
        run(conn, "select 1")
        with self.assertRaises(e.ProgrammingError) as caught:
            conn.tpc_begin(xid)
        self.assertEqual(
            str(caught.exception),
            "tpc_begin() cannot be used inside a transaction"
            " (transaction status INTRANS)",
        )
        with self.assertRaises(e.ProgrammingError) as caught:
            conn.tpc_commit(xid)
        self.assertEqual(
            str(caught.exception),
            "tpc_commit() with an xid cannot be used inside a transaction"
            " (transaction status INTRANS)",
        )
        conn.rollback()
        conn.autocommit = True
        with self.assertRaises(e.ProgrammingError) as caught:
            conn.tpc_begin(xid)
        self.assertEqual(
            str(caught.exception), "tpc_begin() cannot be used in autocommit mode"
        )
        conn.autocommit = False
        with self.assertRaises(e.ProgrammingError) as caught:
            conn.tpc_begin(5)
        self.assertEqual(
            str(caught.exception),
            "a transaction identifier must be a Xid or a str, got int",
        )
        conn.tpc_begin(xid)
        for call, text in [
            (lambda: conn.tpc_begin(xid),
             "tpc_begin() cannot be used during a two-phase transaction"),
            (conn.commit, "commit() cannot be used during a two-phase transaction"),
            (conn.rollback, "rollback() cannot be used during a two-phase transaction"),
            (lambda: conn.transaction().__enter__(),
             "transaction() cannot be used during a two-phase transaction"),
            (lambda: conn.tpc_commit(xid),
             "tpc_commit() with an xid cannot be used during a two-phase transaction"),
            (lambda: conn.tpc_rollback("x"),
             "tpc_rollback() with an xid cannot be used during a two-phase"
             " transaction"),
        ]:
            with self.assertRaises(e.ProgrammingError) as caught:
                call()
            self.assertEqual(str(caught.exception), text)
        conn.tpc_prepare()
        with self.assertRaises(e.ProgrammingError) as caught:
            conn.tpc_prepare()
        self.assertEqual(
            str(caught.exception),
            "tpc_prepare() cannot be used twice in a two-phase transaction",
        )
        conn.tpc_rollback()
        conn.commit()
        conn.close()
        with self.assertRaises(e.OperationalError) as caught_closed:
            conn.tpc_recover()
        self.assertEqual(str(caught_closed.exception), "the connection is closed")

    def test_prepare_of_a_failed_transaction(self) -> None:
        conn = self.conn
        conn.tpc_begin(self.xid())
        with self.assertRaises(e.DataError):
            run(conn, "select 1/0")
        self.assertEqual(status(conn), "INERROR")
        with self.assertRaises(e.OperationalError) as caught:
            conn.tpc_prepare()
        self.assertEqual(
            str(caught.exception),
            "the transaction was rolled back instead of prepared: it had failed or"
            " was not open",
        )
        self.assertIsNone(caught.exception.sqlstate)
        self.assertEqual((status(conn), conn._tpc), ("IDLE", None))
        self.assertEqual(self.mine(), [])
        conn.commit()

    def test_rollback_of_a_failed_transaction(self) -> None:
        conn = self.conn
        conn.tpc_begin(self.xid())
        with self.assertRaises(e.DataError):
            run(conn, "select 1/0")
        conn.tpc_rollback()
        self.assertEqual((status(conn), conn._tpc), ("IDLE", None))

    def test_server_errors(self) -> None:
        conn = self.conn
        xid = self.xid()
        conn.tpc_begin(xid)
        conn.tpc_prepare()
        other = self.connect()
        other.tpc_begin(xid)
        with self.assertRaises(e.ProgrammingError) as caught:
            other.tpc_prepare()
        self.assertEqual(caught.exception.sqlstate, "42710")
        self.assertEqual(
            str(caught.exception),
            f'transaction identifier "{xid}" is already in use',
        )
        self.assertEqual(status(other), "IDLE")
        self.assertEqual(other._tpc, (xid, False))
        other.tpc_rollback()
        self.assertIsNone(other._tpc)
        other.tpc_rollback(xid)
        with self.assertRaises(e.ProgrammingError) as caught:
            conn.tpc_commit()
        self.assertEqual(caught.exception.sqlstate, "42704")
        self.assertEqual(
            str(caught.exception),
            f'prepared transaction with identifier "{xid}" does not exist',
        )
        self.assertIsNone(conn._tpc)
        with self.assertRaises(e.ProgrammingError) as caught:
            conn.tpc_rollback("no such transaction")
        self.assertEqual(caught.exception.sqlstate, "42704")
        self.assertEqual(status(conn), "IDLE")

    def test_transaction_characteristics_apply(self) -> None:
        conn = self.conn
        conn.read_only = True
        conn.tpc_begin(self.xid())
        with self.assertRaises(e.InternalError) as caught:
            run(conn, "insert into t values (1)")
        self.assertEqual(caught.exception.sqlstate, "25006")
        conn.tpc_rollback()


class AsyncTpcTest(AsyncConnTestCase):
    async def test_two_phases(self) -> None:
        conn = await self.connect()
        await arun(conn, "create table t (a int4)")
        await conn.commit()
        gtrid = support.unique_name("tpc")
        xid = conn.xid(7, gtrid, "async")
        self.assertIsNone(await conn.tpc_begin(xid))
        await arun(conn, "insert into t values (1)")
        self.assertIsNone(await conn.tpc_prepare())
        self.assertEqual(await astatus(conn), "IDLE")
        found = [x for x in await conn.tpc_recover() if x.gtrid == gtrid]
        self.assertEqual(found, [xid])
        self.assertIsNone(await conn.tpc_commit())
        self.assertEqual(await arun(conn, "select count(*) from t"), [(b"1",)])
        await conn.rollback()
        await conn.tpc_begin(xid)
        with self.assertRaises(e.ProgrammingError) as caught:
            await conn.commit()
        self.assertEqual(
            str(caught.exception),
            "commit() cannot be used during a two-phase transaction",
        )
        await conn.tpc_prepare()
        self.assertIsNone(await conn.tpc_rollback())
        self.assertEqual(
            [x for x in await conn.tpc_recover() if x.gtrid == gtrid], []
        )

    async def test_recovered_transaction(self) -> None:
        conn = await self.connect()
        gtrid = support.unique_name("tpc")
        await conn.tpc_begin(conn.xid(7, gtrid, "lost"))
        await conn.tpc_prepare()
        conn._tpc = None
        other = await self.connect()
        found = [x for x in await other.tpc_recover() if x.gtrid == gtrid]
        self.assertEqual([x.bqual for x in found], ["lost"])
        await other.tpc_rollback(found[0])
        with self.assertRaises(e.ProgrammingError) as caught:
            await other.tpc_commit(found[0])
        self.assertEqual(caught.exception.sqlstate, "42704")
