package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.SQLException;
import java.sql.Types;
import java.util.SimpleTimeZone;
import java.util.TimeZone;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class TypeBasicsTest {
    @Test
    void oids() {
        assertEquals(0, Oid.UNSPECIFIED);
        // JDBC-TYPES section 5.1 and recorded types.tsv: scalar/array OIDs, not table lookups.
        int[][] pairs = {
            {Oid.BOOL, 16, Oid.BOOL_ARRAY, 1000},
            {Oid.INT2, 21, Oid.INT2_ARRAY, 1005},
            {Oid.INT4, 23, Oid.INT4_ARRAY, 1007},
            {Oid.INT8, 20, Oid.INT8_ARRAY, 1016},
            {Oid.OID, 26, Oid.OID_ARRAY, 1028},
            {Oid.FLOAT4, 700, Oid.FLOAT4_ARRAY, 1021},
            {Oid.FLOAT8, 701, Oid.FLOAT8_ARRAY, 1022},
            {Oid.NUMERIC, 1700, Oid.NUMERIC_ARRAY, 1231},
            {Oid.MONEY, 790, Oid.MONEY_ARRAY, 791},
            {Oid.TEXT, 25, Oid.TEXT_ARRAY, 1009},
            {Oid.VARCHAR, 1043, Oid.VARCHAR_ARRAY, 1015},
            {Oid.BPCHAR, 1042, Oid.BPCHAR_ARRAY, 1014},
            {Oid.NAME, 19, Oid.NAME_ARRAY, 1003},
            {Oid.CHAR, 18, Oid.CHAR_ARRAY, 1002},
            {Oid.BYTEA, 17, Oid.BYTEA_ARRAY, 1001},
            {Oid.DATE, 1082, Oid.DATE_ARRAY, 1182},
            {Oid.TIME, 1083, Oid.TIME_ARRAY, 1183},
            {Oid.TIMETZ, 1266, Oid.TIMETZ_ARRAY, 1270},
            {Oid.TIMESTAMP, 1114, Oid.TIMESTAMP_ARRAY, 1115},
            {Oid.TIMESTAMPTZ, 1184, Oid.TIMESTAMPTZ_ARRAY, 1185},
            {Oid.INTERVAL, 1186, Oid.INTERVAL_ARRAY, 1187},
            {Oid.UUID, 2950, Oid.UUID_ARRAY, 2951},
            {Oid.JSON, 114, Oid.JSON_ARRAY, 199},
            {Oid.JSONB, 3802, Oid.JSONB_ARRAY, 3807},
            {Oid.XML, 142, Oid.XML_ARRAY, 143},
            {Oid.BIT, 1560, Oid.BIT_ARRAY, 1561},
            {Oid.VARBIT, 1562, Oid.VARBIT_ARRAY, 1563},
            {Oid.INET, 869, Oid.INET_ARRAY, 1041},
            {Oid.CIDR, 650, Oid.CIDR_ARRAY, 651},
            {Oid.MACADDR, 829, Oid.MACADDR_ARRAY, 1040},
            {Oid.MACADDR8, 774, Oid.MACADDR8_ARRAY, 775},
            {Oid.POINT, 600, Oid.POINT_ARRAY, 1017},
            {Oid.BOX, 603, Oid.BOX_ARRAY, 1020},
            {Oid.CIRCLE, 718, Oid.CIRCLE_ARRAY, 719},
            {Oid.LINE, 628, Oid.LINE_ARRAY, 629},
            {Oid.LSEG, 601, Oid.LSEG_ARRAY, 1018},
            {Oid.PATH, 602, Oid.PATH_ARRAY, 1019},
            {Oid.POLYGON, 604, Oid.POLYGON_ARRAY, 1027},
            {Oid.TSVECTOR, 3614, Oid.TSVECTOR_ARRAY, 3643},
            {Oid.TSQUERY, 3615, Oid.TSQUERY_ARRAY, 3645},
            {Oid.REFCURSOR, 1790, Oid.REFCURSOR_ARRAY, 2201},
            {Oid.VOID, 2278},
            {Oid.RECORD, 2249, Oid.RECORD_ARRAY, 2287},
            {Oid.UNKNOWN, 705},
            {Oid.REGCLASS, 2205, Oid.REGCLASS_ARRAY, 2210},
            {Oid.REGTYPE, 2206, Oid.REGTYPE_ARRAY, 2211},
            {Oid.REGPROC, 24, Oid.REGPROC_ARRAY, 1008},
            {Oid.XID, 28, Oid.XID_ARRAY, 1011},
            {Oid.CID, 29, Oid.CID_ARRAY, 1012},
            {Oid.TID, 27, Oid.TID_ARRAY, 1010},
            {Oid.PG_LSN, 3220, Oid.PG_LSN_ARRAY, 3221},
            {Oid.JSONPATH, 4072, Oid.JSONPATH_ARRAY, 4073},
            {Oid.INT4RANGE, 3904, Oid.INT4RANGE_ARRAY, 3905},
            {Oid.NUMRANGE, 3906, Oid.NUMRANGE_ARRAY, 3907},
            {Oid.TSTZRANGE, 3910, Oid.TSTZRANGE_ARRAY, 3911},
            {Oid.INT2VECTOR, 22, Oid.INT2VECTOR_ARRAY, 1006},
            {Oid.OIDVECTOR, 30, Oid.OIDVECTOR_ARRAY, 1013},
            {Oid.ACLITEM, 1033, Oid.ACLITEM_ARRAY, 1034},
            {Oid.INT4MULTIRANGE, 4451, Oid.INT4MULTIRANGE_ARRAY, 6150}
        };
        for (int[] row : pairs) {
            for (int i = 0; i < row.length; i += 2) {
                assertEquals(row[i + 1], row[i]);
            }
        }
    }

    @Test
    void pgType() {
        assertType(new PgType(23, "int4", "int4", 4, "java.lang.Integer", 1007, 0, ','),
                23, "int4", "int4", 4, "java.lang.Integer", 1007, 0, ',', false);
        assertType(new PgType(23, "int4", "int4", 4, "java.lang.Integer", 1007, 23, ','),
                23, "int4", "int4", 4, "java.lang.Integer", 1007, 23, ',', true);
        assertType(new PgType(1007, "_int4", "_int4", 2003, "java.sql.Array", 0, 23, ','),
                1007, "_int4", "_int4", 2003, "java.sql.Array", 0, 23, ',', true);
        assertType(new PgType(603, "box", "box", 1111, "org.stuntgres.geometric.PGbox", 1020,
                0, ';'),
                603, "box", "box", 1111, "org.stuntgres.geometric.PGbox", 1020, 0, ';', false);
        assertType(new PgType(1020, "_box", "_box", 2003, "java.sql.Array", 0, 603, ';'),
                1020, "_box", "_box", 2003, "java.sql.Array", 0, 603, ';', true);
        // A visible mixed-case type: the PGobject carries the bare typname (types-user.tsv).
        assertType(new PgType(18745, "\"public\".\"Mixed Case\"", "Mixed Case", Types.VARCHAR,
                "java.lang.String", 0, 0, ','),
                18745, "\"public\".\"Mixed Case\"", "Mixed Case", Types.VARCHAR,
                "java.lang.String", 0, 0, ',', false);
    }

    @Test
    void elementLinks() {
        // The five pg_type.dat links; the other types have none (get-other.tsv compact rows).
        assertEquals(Oid.CHAR, TypeTable.elementOidOf(Oid.NAME));
        assertEquals(Oid.FLOAT8, TypeTable.elementOidOf(Oid.POINT));
        assertEquals(Oid.POINT, TypeTable.elementOidOf(Oid.BOX));
        assertEquals(Oid.POINT, TypeTable.elementOidOf(Oid.LSEG));
        assertEquals(Oid.FLOAT8, TypeTable.elementOidOf(Oid.LINE));
        for (int oid : new int[] {Oid.TEXT, Oid.MONEY, Oid.PATH, Oid.POLYGON, Oid.TID,
                Oid.JSONPATH, Oid.RECORD}) {
            assertEquals(0, TypeTable.elementOidOf(oid));
        }
    }

    @Test
    void elementOf() throws SQLException {
        TypeLookup lookup = new UnusedLookup();
        // A built-in link is answered by the table: the lookup may not be asked.
        assertSame(TypeTable.byName("char"), lookup.elementOf(TypeTable.byName("name")));
        assertSame(TypeTable.byName("name"), lookup.elementOf(TypeTable.byName("_name")));
        assertNull(lookup.elementOf(TypeTable.byName("text")));
    }

    private static void assertType(PgType type, int oid, String name, String objectName,
            int sqlType, String className, int arrayOid, int elementOid, char delimiter,
            boolean array) {
        assertEquals(oid, type.oid());
        assertEquals(name, type.name());
        assertEquals(objectName, type.pgObjectName());
        assertEquals(sqlType, type.sqlType());
        assertEquals(className, type.className());
        assertEquals(arrayOid, type.arrayOid());
        assertEquals(elementOid, type.elementOid());
        assertEquals(delimiter, type.delimiter());
        assertEquals(array, type.isArray());
    }

    @Test
    void context() {
        TypeLookup lookup = new UnusedLookup();
        TimeZone input = new SimpleTimeZone(19_800_000, "context-zone");
        ConversionContext[] contexts = {
            new ConversionContext(input, lookup, false, false),
            new ConversionContext(input, lookup, false, true),
            new ConversionContext(input, lookup, true, false),
            new ConversionContext(input, lookup, true, true)
        };
        assertFalse(contexts[0].stringTypeUnspecified());
        assertFalse(contexts[0].convertBooleanToNumeric());
        assertFalse(contexts[1].stringTypeUnspecified());
        assertTrue(contexts[1].convertBooleanToNumeric());
        assertTrue(contexts[2].stringTypeUnspecified());
        assertFalse(contexts[2].convertBooleanToNumeric());
        assertTrue(contexts[3].stringTypeUnspecified());
        assertTrue(contexts[3].convertBooleanToNumeric());
        for (ConversionContext context : contexts) {
            assertSame(lookup, context.types());
            assertZone(context.defaultZone());
        }
        input.setID("input-mutated");
        input.setRawOffset(0);
        for (ConversionContext context : contexts) {
            TimeZone returned = context.defaultZone();
            assertZone(returned);
            returned.setID("getter-mutated");
            returned.setRawOffset(-3_600_000);
            assertZone(context.defaultZone());
        }
        ConversionContext nulls = new ConversionContext(null, null, false, false);
        assertNull(nulls.defaultZone());
        assertNull(nulls.types());
        assertFalse(nulls.stringTypeUnspecified());
        assertFalse(nulls.convertBooleanToNumeric());
    }

    private static void assertZone(TimeZone zone) {
        assertEquals("context-zone", zone.getID());
        assertEquals(19_800_000, zone.getRawOffset());
    }

    private static final class UnusedLookup implements TypeLookup {
        @Override
        public PgType byOid(int oid) throws SQLException {
            throw new AssertionError("Context must not resolve an OID");
        }

        @Override
        public int oidByName(String name) throws SQLException {
            throw new AssertionError("Context must not resolve a type name");
        }

        @Override
        public int arrayOidByElementName(String elementName) throws SQLException {
            throw new AssertionError("Context must not resolve an array type");
        }
    }
}
