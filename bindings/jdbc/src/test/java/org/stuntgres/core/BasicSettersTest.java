package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;

import java.math.BigDecimal;
import java.sql.SQLException;
import java.sql.Types;
import java.util.TimeZone;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

@UnitTest
class BasicSettersTest {
    // JDBC-TYPES §§8.1–8.3 and set.tsv: pgjdbc 42.7.13 / PostgreSQL 18.6 recordings.
    // PreparedStatement.setNull, setShort, setInt, setLong, setFloat, setDouble,
    // setBoolean, setBigDecimal, setString and setBytes supply the literal witnesses.
    @Test
    void param() {
        ParamValue value = new ParamValue(25, "a");
        assertParam(25, "a", value);
        assertArrayEquals(new byte[] {0x61}, value.bytes());
        assertEquals(0, value.format());
        value = new ParamValue(25, null);
        assertParam(25, null, value);
        assertNull(value.bytes());
        assertEquals(0, value.format());
        value = new ParamValue(25, "a\0b");
        assertParam(25, "a\0b", value);
        assertArrayEquals(new byte[] {0x61, 0, 0x62}, value.bytes());
        assertEquals(1, value.format());
        value = new ParamValue(25, "");
        assertParam(25, "", value);
        assertArrayEquals(new byte[0], value.bytes());
        assertEquals(0, value.format());
        value = new ParamValue(25, "NULL");
        assertParam(25, "NULL", value);
        assertArrayEquals(new byte[] {0x4e, 0x55, 0x4c, 0x4c}, value.bytes());
        assertEquals(0, value.format());
    }

    @Test
    void nulls() throws SQLException {
        int[][] fixed = {
            {Types.BIT, 16}, {Types.BOOLEAN, 16}, {Types.TINYINT, 21}, {Types.SMALLINT, 21},
            {Types.INTEGER, 23}, {Types.BIGINT, 20}, {Types.FLOAT, 701}, {Types.DOUBLE, 701},
            {Types.REAL, 700}, {Types.NUMERIC, 1700}, {Types.DECIMAL, 1700}, {Types.CHAR, 1042},
            {Types.TIME, 0}, {Types.TIMESTAMP, 0}, {Types.NULL, 0}, {Types.OTHER, 0},
            {Types.DISTINCT, 0}, {Types.STRUCT, 0}, {Types.ARRAY, 0},
            {Types.TIME_WITH_TIMEZONE, 0}, {Types.TIMESTAMP_WITH_TIMEZONE, 0},
            {Types.DATE, 1082}, {Types.BINARY, 17}, {Types.VARBINARY, 17},
            {Types.LONGVARBINARY, 17}, {Types.BLOB, 26}, {Types.CLOB, 26},
            {Types.SQLXML, 142}, {Types.REF_CURSOR, 1790}
        };
        for (boolean unspecified : new boolean[] {false, true}) {
            ConversionContext context = ctx(unspecified);
            int stringOid = unspecified ? 0 : 1043;
            for (int[] row : fixed) {
                assertParam(row[1], null, BasicSetters.setNull(row[0], context));
            }
            assertParam(stringOid, null, BasicSetters.setNull(Types.VARCHAR, context));
            assertParam(stringOid, null, BasicSetters.setNull(Types.LONGVARCHAR, context));
            for (int sqlType : new int[] {Types.JAVA_OBJECT, Types.REF, Types.DATALINK,
                    Types.ROWID, Types.NCHAR, Types.NVARCHAR, Types.LONGNVARCHAR, Types.NCLOB,
                    12345}) {
                PSQLException error = assertThrows(PSQLException.class,
                        () -> BasicSetters.setNull(sqlType, context));
                assertEquals(PSQLException.class, error.getClass());
                assertEquals("07006", error.getSQLState());
                assertEquals("The java.sql.Types value " + sqlType
                        + " has no PostgreSQL type.", error.getMessage());
            }
            assertParam(114, null, BasicSetters.setNull(Types.OTHER, "json", context));
            assertParam(1007, null, BasicSetters.setNull(Types.ARRAY, "int4[]", context));
            assertParam(1007, null, BasicSetters.setNull(Types.ARRAY, "_int4", context));
            assertParam(16500, null, BasicSetters.setNull(Types.VARCHAR, "mood", context));
            assertParam(0, null, BasicSetters.setNull(Types.INTEGER, "nosuchtype", context));
            assertParam(25, null, BasicSetters.setNull(Types.INTEGER, "text", context));
            assertParam(23, null, BasicSetters.setNull(Types.REF, "int4", context));
            assertParam(stringOid, null, BasicSetters.setNull(Types.VARCHAR, null, context));
        }
    }

    @Test
    void values() {
        assertParam(16, "TRUE", BasicSetters.setBoolean(true));
        assertParam(16, "FALSE", BasicSetters.setBoolean(false));
        assertParam(21, "-5", BasicSetters.setShort((short) -5));
        assertParam(23, "-2147483648", BasicSetters.setInt(Integer.MIN_VALUE));
        assertParam(20, "9223372036854775807", BasicSetters.setLong(Long.MAX_VALUE));
        assertParam(700, "1.5", BasicSetters.setFloat(1.5f));
        assertParam(700, "NaN", BasicSetters.setFloat(Float.NaN));
        assertParam(701, "-Infinity", BasicSetters.setDouble(Double.NEGATIVE_INFINITY));
        assertParam(1700, "1.50", BasicSetters.setBigDecimal(new BigDecimal("1.50")));
        assertParam(1700, "1000", BasicSetters.setBigDecimal(new BigDecimal("1E+3")));
        assertParam(1700, "1E-20", BasicSetters.setBigDecimal(new BigDecimal("1E-20")));
        assertParam(1700, null, BasicSetters.setBigDecimal(null));
        assertParam(1043, "abc", BasicSetters.setString("abc", ctx(false)));
        assertParam(0, "abc", BasicSetters.setString("abc", ctx(true)));
        assertParam(1043, null, BasicSetters.setString(null, ctx(false)));
        assertParam(0, null, BasicSetters.setString(null, ctx(true)));
        assertParam(17, "\\x6100ff", BasicSetters.setBytes(new byte[] {0x61, 0, -1}));
        assertParam(17, null, BasicSetters.setBytes(null));
    }

    @Test
    void ownedBytesAndNul() {
        byte[] input = {0x61, 0, -1};
        ParamValue value = BasicSetters.setBytes(input);
        assertParam(17, "\\x6100ff", value);
        assertEquals(0, value.format());
        byte[] first = value.bytes();
        byte[] expected = {0x5c, 0x78, 0x36, 0x31, 0x30, 0x30, 0x66, 0x66};
        assertArrayEquals(expected, first);
        input[0] = 0;
        assertParam(17, "\\x6100ff", value);
        assertArrayEquals(expected, value.bytes());
        first[0] = 0;
        byte[] second = value.bytes();
        assertNotSame(first, second);
        assertArrayEquals(expected, second);
        assertParam(17, "\\x6100ff", value);
        assertEquals(0, value.format());
        value = BasicSetters.setBytes(new byte[0]);
        assertParam(17, "\\x", value);
        assertArrayEquals(new byte[] {0x5c, 0x78}, value.bytes());
        assertEquals(0, value.format());
        for (boolean unspecified : new boolean[] {false, true}) {
            ConversionContext context = ctx(unspecified);
            int stringOid = unspecified ? 0 : 1043;
            value = BasicSetters.setString("a\0b", context);
            assertParam(stringOid, "a\0b", value);
            first = value.bytes();
            assertArrayEquals(new byte[] {0x61, 0, 0x62}, first);
            assertEquals(1, value.format());
            first[0] = 0;
            second = value.bytes();
            assertNotSame(first, second);
            assertArrayEquals(new byte[] {0x61, 0, 0x62}, second);
            assertParam(stringOid, "a\0b", value);
            assertEquals(1, value.format());
            for (String text : new String[] {"", "it's", " x ", "a\\b"}) {
                value = BasicSetters.setString(text, context);
                assertParam(stringOid, text, value);
                assertEquals(0, value.format());
            }
            assertArrayEquals(new byte[0], BasicSetters.setString("", context).bytes());
            value = BasicSetters.setString("\ud83d\ude00", context);
            assertParam(stringOid, "\ud83d\ude00", value);
            assertArrayEquals(new byte[] {(byte) 0xf0, (byte) 0x9f, (byte) 0x98,
                    (byte) 0x80}, value.bytes());
            assertEquals(0, value.format());
        }
    }

    @Test
    void numericBoundaries() {
        assertParam(21, "-32768", BasicSetters.setShort(Short.MIN_VALUE));
        assertParam(21, "32767", BasicSetters.setShort(Short.MAX_VALUE));
        assertParam(23, "2147483647", BasicSetters.setInt(Integer.MAX_VALUE));
        assertParam(20, "-9223372036854775808", BasicSetters.setLong(Long.MIN_VALUE));
        assertParam(700, "0.0", BasicSetters.setFloat(0.0f));
        assertParam(700, "-0.0", BasicSetters.setFloat(-0.0f));
        assertParam(700, "Infinity", BasicSetters.setFloat(Float.POSITIVE_INFINITY));
        assertParam(700, "-Infinity", BasicSetters.setFloat(Float.NEGATIVE_INFINITY));
        assertParam(700, "1.0E10", BasicSetters.setFloat(1.0E10f));
        assertParam(701, "0.0", BasicSetters.setDouble(0.0d));
        assertParam(701, "-0.0", BasicSetters.setDouble(-0.0d));
        assertParam(701, "NaN", BasicSetters.setDouble(Double.NaN));
        assertParam(701, "Infinity", BasicSetters.setDouble(Double.POSITIVE_INFINITY));
        assertParam(1700, "123456789012345678901234567890.123456789",
                BasicSetters.setBigDecimal(
                        new BigDecimal("123456789012345678901234567890.123456789")));
        assertParam(1700, "0E-10", BasicSetters.setBigDecimal(new BigDecimal("0E-10")));
    }

    private static void assertParam(int oid, String text, ParamValue value) {
        assertEquals(oid, value.oid());
        assertEquals(text, value.text());
    }

    private static ConversionContext ctx(boolean unspecified) {
        TypeLookup lookup = new TypeLookup() {
            @Override
            public PgType byOid(int oid) {
                return null;
            }

            @Override
            public int oidByName(String name) {
                return "mood".equals(name) ? 16500 : 0;
            }

            @Override
            public int arrayOidByElementName(String elementName) {
                return 0;
            }
        };
        return new ConversionContext(TimeZone.getTimeZone("UTC"), lookup, unspecified, false);
    }
}
