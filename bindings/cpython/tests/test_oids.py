"""Tests of the OID constants (stuntgres/_oids.py); no database."""
from __future__ import annotations

import unittest

from stuntgres import _oids

EXPECTED = (
    ("bool", 16, 1000), ("bytea", 17, 1001), ("name", 19, 1003), ("int8", 20, 1016),
    ("int2", 21, 1005), ("int4", 23, 1007), ("text", 25, 1009), ("oid", 26, 1028),
    ("json", 114, 199), ("float4", 700, 1021), ("float8", 701, 1022),
    ("bpchar", 1042, 1014), ("varchar", 1043, 1015), ("date", 1082, 1182),
    ("time", 1083, 1183), ("timestamp", 1114, 1115), ("timestamptz", 1184, 1185),
    ("interval", 1186, 1187), ("timetz", 1266, 1270), ("numeric", 1700, 1231),
    ("uuid", 2950, 2951), ("jsonb", 3802, 3807),
)


class OidsTest(unittest.TestCase):
    """The constants and the table agree with the recorded catalog values."""

    def test_table(self) -> None:
        self.assertEqual(_oids.BUILTIN_TYPES, EXPECTED)

    def test_constants(self) -> None:
        for name, oid, array_oid in EXPECTED:
            self.assertEqual(getattr(_oids, name.upper() + "_OID"), oid)
            self.assertEqual(getattr(_oids, name.upper() + "_ARRAY_OID"), array_oid)
        self.assertEqual(_oids.INVALID_OID, 0)
        self.assertEqual(_oids.UNKNOWN_OID, 705)

    def test_no_duplicates(self) -> None:
        numbers = [oid for _, oid, _ in EXPECTED] + [arr for _, _, arr in EXPECTED]
        self.assertEqual(len(set(numbers)), 44)
