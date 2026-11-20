"""The OID constants against pg_type of the connected server."""
from __future__ import annotations

from stuntgres import _oids
from tests import support
from tests.support import raw


class OidsCatalogTest(support.DatabaseTestCase):
    """pg_type agrees with stuntgres._oids in every database mode."""

    def test_builtin_types(self) -> None:
        conn = raw.RawConn(self.conninfo)
        self.addCleanup(conn.close)
        names = ", ".join(f"'{name}'" for name, _, _ in _oids.BUILTIN_TYPES)
        rows = conn.execute(
            "select typname, oid, typarray, typdelim from pg_type"
            f" where typname in ({names}) order by oid"
        )
        found = tuple((r[0].decode(), int(r[1]), int(r[2])) for r in rows)
        self.assertEqual(found, _oids.BUILTIN_TYPES)
        self.assertEqual({r[3] for r in rows}, {b","})

    def test_unknown(self) -> None:
        conn = raw.RawConn(self.conninfo)
        self.addCleanup(conn.close)
        rows = conn.execute(
            "select oid, typarray from pg_type where typname = 'unknown'"
        )
        self.assertEqual(rows, [(b"705", b"0")])
