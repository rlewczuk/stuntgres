package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.lang.reflect.InvocationTargetException;
import java.math.BigDecimal;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class RsNumberGettersTest {
    @Test
    void integers(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(
                        "SELECT 42::int4 AS small_value, 9223372036854775807::int8 AS large_value")) {
            assertTrue(rows.next());
            assertEquals(42, rows.getInt(1));
            assertEquals(42L, rows.getLong(1));
            assertEquals((short) 42, rows.getShort(1));
            assertEquals((byte) 42, rows.getByte(1));
            assertEquals(Long.MAX_VALUE, rows.getLong(2));
            assertFalse(rows.wasNull());
            assertFalse(rows.next());
        }
    }

    @Test
    void outOfRange(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(
                        "SELECT NULL::int4 AS missing, 3000000000::int8 AS wide, 300 AS medium")) {
            assertTrue(rows.next());
            assertEquals(0, rows.getInt("missing"));
            assertTrue(rows.wasNull());
            assertGetterError("22003", () -> rows.getInt(2));
            assertFalse(rows.wasNull());
            assertGetterError("22003", () -> rows.getByte("medium"));
            assertFalse(rows.wasNull());
            assertEquals(1, rows.getRow());
            assertEquals(2, rows.findColumn("wide"));
            assertEquals(3000000000L, rows.getLong("wide"));
            assertEquals((short) 300, rows.getShort(3));
            assertFalse(rows.next());
        }
    }

    @Test
    void fromText(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT '12'::text AS good, 'x'::text AS bad")) {
            assertTrue(rows.next());
            assertEquals(12, rows.getInt(1));
            assertGetterError("22003", () -> rows.getInt("bad"));
            assertEquals(12, rows.getInt("good"));
            assertFalse(rows.wasNull());
        }
    }

    @Test
    void booleans(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(
                        "SELECT true AS flag, 't'::text AS text_flag, 1::int4 AS one, 'x'::text")) {
            assertTrue(rows.next());
            assertTrue(rows.getBoolean(1));
            assertTrue(rows.getBoolean(2));
            assertTrue(rows.getBoolean(3));
            assertGetterError("42846", () -> rows.getBoolean(4));
            assertTrue(rows.getBoolean("flag"));
            assertFalse(rows.wasNull());
        }
    }

    @Test
    void decimals(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(
                        "SELECT 1.5::float8 AS d, 1.5::float4 AS f, 1.50::numeric(5,2) AS n")) {
            assertTrue(rows.next());
            assertEquals(1.5d, rows.getDouble(1));
            assertEquals(1.5f, rows.getFloat(2));
            assertEquals(new BigDecimal("1.50"), rows.getBigDecimal(3));
            assertEquals(new BigDecimal("1.5"), getScaledBigDecimal(rows, int.class, 3, 1));
            assertEquals(new BigDecimal("1.50"), rows.getBigDecimal(3));
            assertFalse(rows.wasNull());
        }
    }

    @Test
    void nullValues(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("""
                        SELECT NULL::bool AS b, NULL::int4 AS i, NULL::int8 AS l,
                               NULL::float4 AS f, NULL::float8 AS d, NULL::numeric AS n,
                               false AS not_null_b, 0::int4 AS not_null_i
                        """)) {
            assertTrue(rows.next());
            assertFalse(rows.getBoolean(1));
            assertTrue(rows.wasNull());
            assertEquals((byte) 0, rows.getByte(2));
            assertTrue(rows.wasNull());
            assertEquals((short) 0, rows.getShort(2));
            assertTrue(rows.wasNull());
            assertEquals(0, rows.getInt(2));
            assertTrue(rows.wasNull());
            assertEquals(0L, rows.getLong(3));
            assertTrue(rows.wasNull());
            assertEquals(0.0f, rows.getFloat(4));
            assertTrue(rows.wasNull());
            assertEquals(0.0d, rows.getDouble(5));
            assertTrue(rows.wasNull());
            assertNull(rows.getBigDecimal(6));
            assertTrue(rows.wasNull());
            assertNull(getScaledBigDecimal(rows, int.class, 6, 2));
            assertTrue(rows.wasNull());
            assertGetterError("42703", () -> rows.getInt("absent"));
            assertTrue(rows.wasNull());
            assertFalse(rows.getBoolean("not_null_b"));
            assertFalse(rows.wasNull());
            assertNull(getScaledBigDecimal(rows, String.class, "n", 2));
            assertTrue(rows.wasNull());
            assertEquals(0, rows.getInt("not_null_i"));
            assertFalse(rows.wasNull());
        }
    }

    @Test
    void byLabel(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("""
                        SELECT true AS flag, 42::int4 AS "Count", 2147483648::int8 AS wide,
                               1.5::float4 AS real_value, 2.5::float8 AS double_value,
                               3.50::numeric(5,2) AS decimal_value
                        """)) {
            assertTrue(rows.next());
            assertTrue(rows.getBoolean("flag"));
            assertEquals((byte) 42, rows.getByte("count"));
            assertEquals((short) 42, rows.getShort("count"));
            assertEquals(42, rows.getInt("count"));
            assertEquals(2147483648L, rows.getLong("wide"));
            assertEquals(1.5f, rows.getFloat("real_value"));
            assertEquals(2.5d, rows.getDouble("double_value"));
            assertEquals(new BigDecimal("3.50"), rows.getBigDecimal("decimal_value"));
            assertEquals(new BigDecimal("3.5"),
                    getScaledBigDecimal(rows, String.class, "decimal_value", 1));
            assertFalse(rows.wasNull());
        }
    }

    @Test
    void closed(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            ResultSet rows = stmt.executeQuery("SELECT 1 AS n");
            try (rows) {
                assertTrue(rows.next());
                assertEquals(1, rows.findColumn("n"));
                rows.close();
                assertGetterError("55000", () -> rows.getInt(0));
                assertGetterError("55000", () -> rows.getInt("n"));
                assertGetterError("55000", () -> rows.getInt("absent"));
            }
        }
    }

    @Test
    void noCurrentRow(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 1 AS n")) {
            assertGetterError("24000", () -> rows.getInt(1));
            assertGetterError("24000", () -> rows.getInt("n"));
            assertTrue(rows.next());
            assertGetterError("22023", () -> rows.getInt(2));
            assertEquals(1, rows.getInt(1));
            assertFalse(rows.next());
            assertGetterError("24000", () -> rows.getInt(1));
            assertGetterError("24000", () -> rows.getInt("n"));
        }
    }

    private static BigDecimal getScaledBigDecimal(
            ResultSet rows, Class<?> columnType, Object column, int scale) {
        String call = "ResultSet.getBigDecimal(" + column + ", " + scale + ")";
        try {
            return (BigDecimal) ResultSet.class.getMethod("getBigDecimal", columnType, int.class)
                    .invoke(rows, column, scale);
        } catch (InvocationTargetException failure) {
            Throwable cause = failure.getCause();
            String detail = cause instanceof SQLException sql
                    ? " (SQLState " + sql.getSQLState() + ")" : "";
            throw new AssertionError(call + detail, cause);
        } catch (ReflectiveOperationException failure) {
            throw new AssertionError(call, failure);
        }
    }

    private static void assertGetterError(String state, Executable call) {
        SQLException failure = assertSqlState(state, call);
        assertEquals("PSQLException", failure.getClass().getSimpleName());
        assertEquals(0, failure.getErrorCode());
        assertNull(failure.getNextException());
    }
}
