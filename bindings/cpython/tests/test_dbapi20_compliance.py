"""The vendored DB-API 2.0 compliance suite, run against stuntgres."""
from __future__ import annotations

import stuntgres
from tests import support
from tests.third_party import dbapi20


class ComplianceTest(support.DatabaseTestCase, dbapi20.DatabaseAPI20Test):
    """Every case of the suite, on a database of its own."""

    driver = stuntgres
    connect_kw_args: dict[str, object] = {}

    def setUp(self) -> None:
        super().setUp()
        self.connect_args = (self.conninfo,)

    def tearDown(self) -> None:
        """Nothing to drop: the database belongs to this test alone."""

    def test_non_idempotent_close(self) -> None:
        """Override: close() may be called twice (the suite wants an Error)."""
        con = self._connect()
        con.close()
        con.close()
        self.assertTrue(con.closed)

    def test_nextset(self) -> None:
        """Override: the suite's helper needs a procedure with two result sets."""
        con = self._connect()
        try:
            cur = con.cursor()
            self.executeDDL1(cur)
            for sql in self._populate():
                cur.execute(sql)
            cur.execute(
                "select count(*) from %sbooze; select name from %sbooze"
                % (self.table_prefix, self.table_prefix)
            )
            self.assertEqual(cur.fetchone(), (len(self.samples),))
            self.assertIs(cur.nextset(), True)
            self.assertEqual(len(cur.fetchall()), len(self.samples))
            self.assertIsNone(cur.nextset())
        finally:
            con.close()

    def test_setoutputsize(self) -> None:
        """Override: setoutputsize does nothing in this driver."""
        con = self._connect()
        try:
            cur = con.cursor()
            cur.setoutputsize(1000)
            cur.setoutputsize(2000, 0)
            cur.execute("select 'x'")
            self.assertEqual(cur.fetchone(), ("x",))
        finally:
            con.close()
