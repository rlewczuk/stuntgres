package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;

import java.math.BigDecimal;
import java.sql.SQLException;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.stuntgres.geometric.PGpoint;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

@UnitTest
class ArrayFormatTest {
    /** The literals are the toString texts of array-format.tsv for the same elements. */
    @Test
    void recordedTexts() throws SQLException {
        assertEquals("{\"1\",\"2\",\"3\"}", ArrayFormat.format(new Integer[] {1, 2, 3}, ','));
        assertEquals("{}", ArrayFormat.format(new Integer[] {}, ','));
        assertEquals("{\"1\",NULL}", ArrayFormat.format(new Integer[] {1, null}, ','));
        assertEquals("{{\"1\",\"2\"},{\"3\",\"4\"}}",
                ArrayFormat.format(new Integer[][] {{1, 2}, {3, 4}}, ','));
        assertEquals("{{},{}}", ArrayFormat.format(new Integer[][] {{}, {}}, ','));
        assertEquals("{{{\"1\"}}}", ArrayFormat.format(new Integer[][][] {{{1}}}, ','));
        assertEquals("{\"1\",\"2\",\"3.0\"}", ArrayFormat.format(new Object[] {"1", 2L, 3.0}, ','));
        assertEquals("{\"1.5\",\"NaN\",\"Infinity\"}", ArrayFormat.format(
                new Double[] {1.5, Double.NaN, Double.POSITIVE_INFINITY}, ','));
        assertEquals("{\"1.50\",NULL,\"1E+3\"}", ArrayFormat.format(
                new BigDecimal[] {new BigDecimal("1.50"), null, new BigDecimal("1E+3")}, ','));
        assertEquals("{1,0,NULL}", ArrayFormat.format(new Boolean[] {true, false, null}, ','));
        assertEquals("{\"a b\",\"c,d\",\"e\\\"f\",\"g\\\\h\",NULL,\"NULL\",\"\",\"{x}\"}",
                ArrayFormat.format(new String[] {"a b", "c,d", "e\"f", "g\\h", null, "NULL", "",
                    "{x}"}, ','));
        assertEquals("{\"\\\\x00ff41\",\"\\\\x\",NULL}", ArrayFormat.format(
                new byte[][] {{0, (byte) 0xff, 0x41}, {}, null}, ','));
        assertEquals("{\"a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11\",NULL}", ArrayFormat.format(
                new UUID[] {UUID.fromString("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"), null}, ','));
        assertEquals("{\"(1.0,2.0)\",\"(3.0,4.0)\"}", ArrayFormat.format(
                new Object[] {new PGpoint(1, 2), new PGpoint(3, 4)}, ','));

        // Remaining createArrayOf text projections; parsing and type lookup are not exercised.
        assertEquals("{}", ArrayFormat.format(new Integer[][] {}, ','));
        assertEquals("{{\"1\"},{\"2\"}}", ArrayFormat.format(
                new Object[] {new Object[] {1}, new Object[] {2}}, ','));
        assertEquals("{\"1\",\"x\"}", ArrayFormat.format(new String[] {"1", "x"}, ','));
        // Row 15 uses the design's quoted primitive text instead of the recorded binary text.
        assertEquals("{{\"1\",\"2\"}}",
                ArrayFormat.format(new Object[] {new int[] {1, 2}}, ','));
        // Rows 16-18 (INT4, integer, int) share this formatter-only projection.
        assertEquals("{\"1\"}", ArrayFormat.format(new Integer[] {1}, ','));
        assertEquals("{\"1\",\"-1\"}", ArrayFormat.format(new Short[] {1, -1}, ','));
        assertEquals("{\"9223372036854775807\"}",
                ArrayFormat.format(new Long[] {Long.MAX_VALUE}, ','));
        assertEquals("{\"1.5\",\"NaN\",\"Infinity\",\"0.1\"}", ArrayFormat.format(
                new Float[] {1.5f, Float.NaN, Float.POSITIVE_INFINITY, 0.1f}, ','));
        assertEquals("{\"1.5\",\"NaN\",\"-Infinity\",\"1.0E300\",\"0.1\"}", ArrayFormat.format(
                new Double[] {1.5, Double.NaN, Double.NEGATIVE_INFINITY, 1e300, 0.1}, ','));
        assertEquals("{\"a b\",\"c,d\",\"e\\\"f\",\"g\\\\h\",NULL,\"NULL\",\"\",\"{x}\","
                + "\"null\",\"a'b\",\"tab\there\",\"nl\nx\",\" lead\",\"ü😀\",\"a;b\",\"}\"}",
                ArrayFormat.format(new String[] {"a b", "c,d", "e\"f", "g\\h", null, "NULL", "",
                    "{x}", "null", "a'b", "tab\there", "nl\nx", " lead", "ü😀", "a;b", "}"}, ','));
        assertEquals("{{\"a\",\"b\"},{\"c\",NULL}}",
                ArrayFormat.format(new String[][] {{"a", "b"}, {"c", null}}, ','));
        assertEquals("{\"a\"}", ArrayFormat.format(new String[] {"a"}, ','));

        // Rows 33-36 and 40 use recorded element text, not temporal/geometry conversions.
        assertEquals("{\"2020-01-02\",NULL}",
                ArrayFormat.format(new String[] {"2020-01-02", null}, ','));
        assertEquals("{\"2020-01-02 10:11:12.123456789\"}",
                ArrayFormat.format(new String[] {"2020-01-02 10:11:12.123456789"}, ','));
        assertEquals("{\"2020-01-02 10:11:12.5\"}",
                ArrayFormat.format(new String[] {"2020-01-02 10:11:12.5"}, ','));
        assertEquals("{\"10:11:12\"}", ArrayFormat.format(new String[] {"10:11:12"}, ','));
        assertEquals("{\"{\\\"a\\\":1}\",\"[1,2]\"}",
                ArrayFormat.format(new String[] {"{\"a\":1}", "[1,2]"}, ','));
        assertEquals("{\"(1.0,2.0),(3.0,4.0)\";\"(5.0,6.0),(7.0,8.0)\"}",
                ArrayFormat.format(new Object[] {"(1.0,2.0),(3.0,4.0)",
                    "(5.0,6.0),(7.0,8.0)"}, ';'));
        assertEquals("{\"ok\",\"sad\"}", ArrayFormat.format(new String[] {"ok", "sad"}, ','));
        assertEquals("{\"red\"}", ArrayFormat.format(new String[] {"red"}, ','));

        // Rows 6/9 are representation/factory failures; 14/52 are null factory results.
        // Rows 19/20 are type-name lookup failures. JDBC-DESIGN-CORE owns these outcomes.
        // Row 30: generic scalar Booleans keep their quoted toString text.
        assertEquals("{\"1\",\"true\",\"2.5\"}",
                ArrayFormat.format(new Object[] {1, true, 2.5}, ','));
    }

    @Test
    void primitivesAndDelimiters() throws SQLException {
        assertEquals("{\"1\",\"2\"}", ArrayFormat.format(new int[] {1, 2}, ','));
        assertEquals("{{\"1\",\"2\"},{\"3\",\"4\"}}",
                ArrayFormat.format(new int[][] {{1, 2}, {3, 4}}, ','));
        assertEquals("{1,0}", ArrayFormat.format(new boolean[] {true, false}, ','));
        assertEquals("{\"1.5\",\"NaN\"}", ArrayFormat.format(new double[] {1.5, Double.NaN}, ','));
        assertEquals("{\"a\";\"b\"}", ArrayFormat.format(new String[] {"a", "b"}, ';'));
        assertEquals("{\"1\",\"2\"}", ArrayFormat.format(new long[] {1, 2}, ','));
        assertEquals("{\"1.5\"}", ArrayFormat.format(new float[] {1.5f}, ','));
        assertEquals("{\"1\"}", ArrayFormat.format(new short[] {1}, ','));
        // Row 50 shares the int[] assertion above, with decision 8's quoted text.
        assertEquals("{{\"a\";\"b\"};{\"c\";NULL}}",
                ArrayFormat.format(new String[][] {{"a", "b"}, {"c", null}}, ';'));
        assertEquals("{{1,0,NULL},{NULL,1,0}}", ArrayFormat.format(
                new Boolean[][] {{true, false, null}, {null, true, false}}, ','));
        assertEquals("{{1,0},{0,1}}",
                ArrayFormat.format(new boolean[][] {{true, false}, {false, true}}, ','));
        assertEquals("{{1,0,NULL},{0,1}}", ArrayFormat.format(
                new Object[] {new Boolean[] {true, false, null}, new boolean[] {false, true}}, ','));
        assertEquals("{{\"\\\\x0102\",\"\\\\x\"},{NULL,\"\\\\xff\"}}", ArrayFormat.format(
                new byte[][][] {{{1, 2}, {}}, {null, {(byte) 0xff}}}, ','));
        assertEquals("{{\"\\\\x0102\",\"\\\\x\",NULL}}",
                ArrayFormat.format(new Object[] {new byte[][] {{1, 2}, {}, null}}, ','));

        // Formatting borrows the arrays; it does not rewrite their elements or nesting.
        Boolean[] booleans = {true, false, null};
        Object[] nested = {booleans};
        assertEquals("{{1,0,NULL}}", ArrayFormat.format(nested, ','));
        assertSame(booleans, nested[0]);
        assertArrayEquals(new Boolean[] {true, false, null}, booleans);
        byte[] bytes = {0, (byte) 0xff, 0x41};
        byte[][] bytea = {bytes, {}, null};
        assertEquals("{\"\\\\x00ff41\",\"\\\\x\",NULL}", ArrayFormat.format(bytea, ','));
        assertSame(bytes, bytea[0]);
        assertArrayEquals(new byte[] {0, (byte) 0xff, 0x41}, bytes);
        assertArrayEquals(new byte[] {}, bytea[1]);
        assertSame(null, bytea[2]);
        SQLException e = assertThrows(SQLException.class, () -> ArrayFormat.format("x", ','));
        assertEquals("07006", e.getSQLState());
        assertEquals("The elements of an array must be given as a Java array.", e.getMessage());
        assertEquals("07006", assertThrows(SQLException.class,
                () -> ArrayFormat.format(new byte[] {1}, ',')).getSQLState());
        assertEquals(PSQLException.class, e.getClass());
        SQLException nullInput = assertThrows(PSQLException.class,
                () -> ArrayFormat.format(null, ','));
        assertEquals("07006", nullInput.getSQLState());
        assertEquals("The elements of an array must be given as a Java array.",
                nullInput.getMessage());
        SQLException byteInput = assertThrows(PSQLException.class,
                () -> ArrayFormat.format(new byte[] {1}, ','));
        assertEquals("07006", byteInput.getSQLState());
        assertEquals("The elements of an array must be given as a Java array.",
                byteInput.getMessage());

        // Row 32 rejects a direct byte[] leaf, not nested typed bytea arrays above.
        UnsupportedOperationException byteLeaf = assertThrows(UnsupportedOperationException.class,
                () -> ArrayFormat.format(new Object[] {new byte[] {1, 2}}, ','));
        assertEquals(UnsupportedOperationException.class, byteLeaf.getClass());
        assertEquals("byte[] nested inside Object[]", byteLeaf.getMessage());
    }

    @Test
    void arrayTypes() {
        assertEquals(Oid.INT4_ARRAY, ArrayFormat.arrayOid(new int[0]));
        assertEquals(Oid.INT4_ARRAY, ArrayFormat.arrayOid(new Integer[0][0]));
        assertEquals(Oid.INT8_ARRAY, ArrayFormat.arrayOid(new long[0]));
        assertEquals(Oid.INT2_ARRAY, ArrayFormat.arrayOid(new Short[0]));
        assertEquals(Oid.FLOAT4_ARRAY, ArrayFormat.arrayOid(new float[0]));
        assertEquals(Oid.FLOAT8_ARRAY, ArrayFormat.arrayOid(new Double[0]));
        assertEquals(Oid.BOOL_ARRAY, ArrayFormat.arrayOid(new boolean[0]));
        assertEquals(Oid.VARCHAR_ARRAY, ArrayFormat.arrayOid(new String[0][0]));
        assertEquals(Oid.BYTEA_ARRAY, ArrayFormat.arrayOid(new byte[0][0]));
        assertEquals(Oid.NUMERIC_ARRAY, ArrayFormat.arrayOid(new BigDecimal[0]));
        assertEquals(Oid.UUID_ARRAY, ArrayFormat.arrayOid(new UUID[0]));
        assertEquals(0, ArrayFormat.arrayOid(new Object[0]));
        assertEquals(Oid.INT4_ARRAY, ArrayFormat.arrayOid(new Integer[] {null}));
        assertEquals(Oid.INT8_ARRAY, ArrayFormat.arrayOid(new Long[0][0]));
        assertEquals(Oid.INT2_ARRAY, ArrayFormat.arrayOid(new short[0][0]));
        assertEquals(Oid.FLOAT4_ARRAY, ArrayFormat.arrayOid(new Float[0][0]));
        assertEquals(Oid.FLOAT8_ARRAY, ArrayFormat.arrayOid(new double[0][0]));
        assertEquals(Oid.BOOL_ARRAY, ArrayFormat.arrayOid(new Boolean[0][0]));
        assertEquals(Oid.BYTEA_ARRAY, ArrayFormat.arrayOid(new byte[0][0][0]));
        assertEquals(Oid.BYTEA_ARRAY, ArrayFormat.arrayOid(new byte[][] {null}));
        assertEquals(Oid.NUMERIC_ARRAY, ArrayFormat.arrayOid(new BigDecimal[0][0]));
        assertEquals(Oid.UUID_ARRAY, ArrayFormat.arrayOid(new UUID[0][0]));
        // Runtime component classes, not values or type-name lookup, determine these OIDs.
        assertEquals(0, ArrayFormat.arrayOid(new Object[] {1, true, "x"}));
        assertEquals(0, ArrayFormat.arrayOid(new Object[] {new int[] {1, 2}}));
        assertEquals(0, ArrayFormat.arrayOid(new Object[] {new byte[][] {{1, 2}}}));
        assertEquals(0, ArrayFormat.arrayOid(new PGpoint[0]));
        assertEquals(0, ArrayFormat.arrayOid(new char[0]));
        assertEquals(0, ArrayFormat.arrayOid(new byte[0]));
    }
}
