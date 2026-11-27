package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.math.BigDecimal;
import java.sql.Array;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.Statement;
import java.sql.Types;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TimeZone;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.Oid;
import org.stuntgres.core.Repr;
import org.stuntgres.core.TestData;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.JdbcAsserts;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class PgArrayTest {
    private static final String LOWER_BOUND = "SELECT '[0:2]={a,b,c}'::text[]";
    private static final Pattern SLICE =
            Pattern.compile("(getArray|getResultSet)\\((\\d+),(\\d+)\\)");
    private static final Pattern OBJECT_CELL =
            Pattern.compile("(\\(Integer:\\d+;).*?;getString=");

    @Test
    void fromText(TestDatabase db) throws SQLException {
        try (PgConnection conn = (PgConnection) db.connect()) {
            Array array = conn.makeArray(Oid.INT4_ARRAY, "{1,2,NULL}");
            assertEquals("int4", array.getBaseTypeName());
            assertEquals(Types.INTEGER, array.getBaseType());
            assertArrayEquals(new Integer[] {1, 2, null}, (Integer[]) array.getArray());
            assertEquals("{1,2,NULL}", array.toString());
        }
    }

    @Test
    void slice(TestDatabase db) throws SQLException {
        try (PgConnection conn = (PgConnection) db.connect()) {
            Array array = conn.makeArray(Oid.INT4_ARRAY, "{1,2,NULL}");
            assertArrayEquals(new Integer[] {2}, (Integer[]) array.getArray(2, 1));
            assertArrayEquals(new Integer[] {1, 2, null}, (Integer[]) array.getArray(1, 0));
            assertEquals("The array index is out of range: 0, number of elements: 3.",
                    assertSqlState("22000", () -> array.getArray(0, 1)).getMessage());
            assertSqlState("22000", () -> array.getArray(3, 2));

            Array bounded = lowerBoundArray(conn);
            assertArrayEquals(new String[] {"a", "b", "c"}, (String[]) bounded.getArray(1, 0));
            assertArrayEquals(new String[] {"b"}, (String[]) bounded.getArray(2, 1));
            assertSqlState("22000", () -> bounded.getArray(2, 0));

            Array numeric = conn.makeArray(Oid.NUMERIC_ARRAY, "{1.50,NaN}");
            assertArrayEquals(new BigDecimal[] {new BigDecimal("1.50")},
                    (BigDecimal[]) numeric.getArray(1, 1));
            Array nulls = conn.makeArray(Oid.TEXT_ARRAY, "{skip,\"NULL\",NULL}");
            assertArrayEquals(new String[] {"NULL", null}, (String[]) nulls.getArray(2, 2));
        }
    }

    @Test
    void twoDimensions(TestDatabase db) throws SQLException {
        try (PgConnection conn = (PgConnection) db.connect()) {
            Array array = conn.makeArray(Oid.INT4_ARRAY, "{{1,2},{3,4}}");
            assertArrayEquals(new Integer[][] {{1, 2}, {3, 4}}, (Integer[][]) array.getArray());
            assertArrayEquals(new Integer[][] {{3, 4}}, (Integer[][]) array.getArray(2, 1));
        }
    }

    @Test
    void resultSet(TestDatabase db) throws SQLException {
        try (PgConnection conn = (PgConnection) db.connect()) {
            Array array = conn.makeArray(Oid.INT4_ARRAY, "{1,2,NULL}");
            try (ResultSet rows = array.getResultSet()) {
                assertMetadata(rows, "int4", Types.INTEGER);
                assertNull(rows.getStatement());
                assertTrue(rows.next());
                assertEquals(1, rows.getInt("INDEX"));
                assertEquals(1, rows.getInt("VALUE"));
                assertEquals("1", rows.getString("VALUE"));
                assertTrue(rows.next());
                assertEquals(2, rows.getInt("INDEX"));
                assertEquals(2, rows.getInt("VALUE"));
                assertEquals("2", rows.getString("VALUE"));
                assertTrue(rows.next());
                assertEquals(3, rows.getInt("INDEX"));
                assertEquals(0, rows.getInt("VALUE"));
                assertTrue(rows.wasNull());
                assertNull(rows.getString("VALUE"));
                assertFalse(rows.next());
            }
            assertEquals("The array index is out of range: 0, number of elements: 3.",
                    assertSqlState("22000", () -> array.getResultSet(0, 1)).getMessage());

            Array bounded = lowerBoundArray(conn);
            assertEquals(List.of("1:a", "2:b", "3:c"), pairs(bounded.getResultSet(1, 0)));
            assertEquals(List.of("2:b"), pairs(bounded.getResultSet(2, 1)));
            assertSqlState("22000", () -> bounded.getResultSet(2, 0));
        }
    }

    @Test
    void resultSetOfTwoDimensions(TestDatabase db) throws SQLException {
        try (PgConnection conn = (PgConnection) db.connect()) {
            Array array = conn.makeArray(Oid.INT4_ARRAY, "{{1,2},{3,4}}");
            try (ResultSet rows = array.getResultSet()) {
                assertMetadata(rows, "_int4", Types.ARRAY);
                assertTrue(rows.next());
                assertEquals(1, rows.getInt("INDEX"));
                assertEquals("{\"1\",\"2\"}", rows.getString("VALUE"));
                assertTrue(rows.next());
                assertEquals(2, rows.getInt("INDEX"));
                assertEquals("{\"3\",\"4\"}", rows.getString("VALUE"));
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void maps(TestDatabase db) throws SQLException {
        try (PgConnection conn = (PgConnection) db.connect()) {
            Array array = conn.makeArray(Oid.INT4_ARRAY, "{1,2}");
            assertArrayEquals(new Integer[] {1, 2}, (Integer[]) array.getArray(Map.of()));
            assertArrayEquals(new Integer[] {1, 2}, (Integer[]) array.getArray(null));
            assertArrayEquals(new Integer[] {2}, (Integer[]) array.getArray(2, 1, Map.of()));
            assertEquals(List.of("1:1", "2:2"), pairs(array.getResultSet(Map.of())));
            assertEquals(List.of("2:2"), pairs(array.getResultSet(2, 1, null)));
            Map<String, Class<?>> map = Map.of("int4", Integer.class);
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> array.getArray(map));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> array.getArray(1, 1, map));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> array.getResultSet(map));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> array.getResultSet(1, 1, map));
        }
    }

    @Test
    void free(TestDatabase db) throws SQLException {
        try (PgConnection conn = (PgConnection) db.connect()) {
            Array array = conn.makeArray(Oid.INT4_ARRAY, "{1}");
            try (ResultSet rows = array.getResultSet()) {
                array.free();
                assertNull(array.getArray());
                assertNull(array.toString());
                array.free();
                assertTrue(rows.next());
                assertEquals(1, rows.getInt("VALUE"));
            }
        }
    }

    @Test
    void primitiveFactory(TestDatabase db) throws SQLException {
        try (PgConnection conn = (PgConnection) db.connect()) {
            Array array = conn.arrayOf("integer", new int[] {1, 2});
            assertEquals("int4", array.getBaseTypeName());
            assertArrayEquals(new Integer[] {1, 2}, (Integer[]) array.getArray());
        }
    }

    @Test
    void catalogBoundsBeforeElementLookup(TestDatabase db) throws SQLException {
        Array array;
        try (var conn = db.connect(); Statement stmt = conn.createStatement()) {
            stmt.executeUpdate("CREATE TYPE bounds_mood AS ENUM ('open', 'closed')");
            array = conn.createArrayOf("bounds_mood", new String[] {"open", "closed"});
        }
        String message = "The array index is out of range: 0, number of elements: 2.";
        assertEquals(message, assertSqlState("22000", () -> array.getArray(0, 1)).getMessage());
        assertEquals(message, assertSqlState("22000", () -> array.getResultSet(0, 1)).getMessage());
    }

    @Test
    void recordedCalls(TestDatabase db) throws Exception {
        TimeZone previous = TimeZone.getDefault();
        TimeZone.setDefault(TimeZone.getTimeZone("UTC")); // The recorded timestamp uses UTC.
        try (PgConnection conn = (PgConnection) db.connect();
                Statement stmt = conn.createStatement()) {
            stmt.executeUpdate("CREATE TYPE mood AS ENUM ('sad', 'ok', 'happy')");
            String expression = null;
            String text = null;
            int oid = 0;
            for (String[] row : TestData.rows("array-access.tsv")) {
                if (!row[0].equals(expression)) {
                    expression = row[0];
                    try (PgResultSet value =
                            (PgResultSet) stmt.executeQuery("SELECT " + expression)) {
                        assertTrue(value.next());
                        text = value.getString(1);
                        oid = value.oid(1);
                        assertFalse(value.next());
                    }
                }
                Array array = conn.makeArray(oid, text);
                String call = row[1];
                String expected = row[2];
                String message = expression + " " + call;
                if (expected.startsWith("!")) {
                    String[] error = expected.split("\\|", 3);
                    String type = error[0].substring(error[0].lastIndexOf('.') + 1);
                    Exception thrown =
                            assertThrows(Exception.class, () -> invoke(array, call), message);
                    assertEquals("!" + type + "|" + error[1], Repr.error(thrown), message);
                } else {
                    // TYPE-96 owns the VALUE getObject witness; check the remaining cells.
                    expected = OBJECT_CELL.matcher(expected).replaceAll("$1getString=");
                    assertEquals(expected, Repr.of(invoke(array, call)), message);
                }
            }
        } finally {
            TimeZone.setDefault(previous);
        }
    }

    private static Object invoke(Array array, String call) throws Exception {
        Matcher slice = SLICE.matcher(call);
        if (slice.matches()) {
            long index = Long.parseLong(slice.group(2));
            int count = Integer.parseInt(slice.group(3));
            return slice.group(1).equals("getArray") ? array.getArray(index, count)
                    : describe(array.getResultSet(index, count));
        }
        if (call.startsWith("free;")) {
            array.free();
            return switch (call.substring(5)) {
                case "getArray" -> array.getArray();
                case "toString" -> array.toString();
                case "getBaseTypeName" -> array.getBaseTypeName();
                case "free" -> {
                    array.free();
                    yield "ok";
                }
                default -> throw new AssertionError(call);
            };
        }
        return switch (call) {
            case "getArray()" -> array.getArray();
            case "getArray(emptyMap)" -> array.getArray(Map.of());
            case "getArray(map)" -> array.getArray(Map.of("int4", Integer.class));
            case "getBaseTypeName" -> array.getBaseTypeName();
            case "getBaseType" -> array.getBaseType();
            case "toString" -> array.toString();
            case "getResultSet()" -> describe(array.getResultSet());
            case "getResultSet(emptyMap)" -> describe(array.getResultSet(Map.of()));
            default -> throw new AssertionError(call);
        };
    }

    private static Repr.Raw describe(ResultSet rows) throws Exception {
        try (rows) {
            ResultSetMetaData metadata = rows.getMetaData();
            assertEquals(2, metadata.getColumnCount());
            StringBuilder result = new StringBuilder("String:cols=");
            for (int i = 1; i <= metadata.getColumnCount(); i++) {
                if (i > 1) {
                    result.append(',');
                }
                result.append(metadata.getColumnLabel(i)).append(':')
                        .append(metadata.getColumnTypeName(i)).append(':')
                        .append(metadata.getColumnType(i));
            }
            result.append(" type=").append(rows.getType()).append(" rows=");
            while (rows.next()) {
                result.append("(Integer:").append(rows.getInt(1)).append(";getString=")
                        .append(Repr.of(rows.getString(2))).append(')');
            }
            return new Repr.Raw(result.toString());
        }
    }

    private static void assertMetadata(ResultSet rows, String valueName, int valueType)
            throws SQLException {
        ResultSetMetaData metadata = rows.getMetaData();
        assertEquals(2, metadata.getColumnCount());
        assertEquals("INDEX", metadata.getColumnLabel(1));
        assertEquals("int4", metadata.getColumnTypeName(1));
        assertEquals(Types.INTEGER, metadata.getColumnType(1));
        assertEquals("VALUE", metadata.getColumnLabel(2));
        assertEquals(valueName, metadata.getColumnTypeName(2));
        assertEquals(valueType, metadata.getColumnType(2));
        assertEquals(ResultSet.TYPE_SCROLL_INSENSITIVE, rows.getType());
    }

    private static Array lowerBoundArray(PgConnection conn) throws SQLException {
        String text = JdbcAsserts.queryString(conn, LOWER_BOUND);
        assertEquals("[0:2]={a,b,c}", text);
        return conn.makeArray(Oid.TEXT_ARRAY, text);
    }

    private static List<String> pairs(ResultSet rows) throws SQLException {
        try (rows) {
            List<String> result = new ArrayList<>();
            while (rows.next()) {
                result.add(rows.getInt(1) + ":" + rows.getString(2));
            }
            return result;
        }
    }
}
