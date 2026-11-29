package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.math.BigDecimal;
import java.net.InetAddress;
import java.sql.Array;
import java.sql.Blob;
import java.sql.Clob;
import java.sql.Connection;
import java.sql.Date;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.SQLXML;
import java.sql.Statement;
import java.sql.Timestamp;
import java.sql.Types;
import java.time.Instant;
import java.time.LocalDate;
import java.time.LocalDateTime;
import java.time.LocalTime;
import java.time.OffsetDateTime;
import java.time.OffsetTime;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class RsObjectGettersTest {
    @Test
    void defaultClasses(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("""
                        SELECT 7::int4, 2147483648::int8, 1.250::numeric(6,3), 1.5::float8,
                               true, 'plain'::text, DATE '2020-01-02',
                               TIMESTAMP '2020-01-02 10:11:12', '\\x0001ff'::bytea,
                               'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11'::uuid
                        """)) {
            assertTrue(rows.next());
            assertValue(7, rows.getObject(1));
            assertValue(2147483648L, rows.getObject(2));
            assertValue(new BigDecimal("1.250"), rows.getObject(3));
            assertValue(1.5, rows.getObject(4));
            assertValue(true, rows.getObject(5));
            assertValue("plain", rows.getObject(6));
            assertValue(Date.valueOf("2020-01-02"), rows.getObject(7));
            assertValue(Timestamp.valueOf("2020-01-02 10:11:12"), rows.getObject(8));
            assertArrayEquals(new byte[] {0, 1, (byte) 0xff},
                    assertInstanceOf(byte[].class, rows.getObject(9)));
            assertValue(UUID.fromString("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"),
                    rows.getObject(10));
        }
    }

    @Test
    void javaTime(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("""
                        SELECT DATE '2020-01-02', TIMESTAMP '2020-01-02 10:11:12',
                               TIMESTAMPTZ '2020-01-02 12:11:12+02'
                        """)) {
            assertTrue(rows.next());
            assertEquals(LocalDate.of(2020, 1, 2), rows.getObject(1, LocalDate.class));
            assertEquals(LocalDateTime.of(2020, 1, 2, 10, 11, 12),
                    rows.getObject(2, LocalDateTime.class));
            assertEquals(OffsetDateTime.parse("2020-01-02T10:11:12Z"),
                    rows.getObject(3, OffsetDateTime.class));
        }
    }

    @Test
    void wrongClass(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 7::int4")) {
            assertTrue(rows.next());
            assertPsqlState("42821", () -> rows.getObject(1, LocalDate.class));
        }
    }

    @Test
    void arrays(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(
                        "SELECT '{1,2}'::int4[] AS numbers, 7::int4 AS scalar")) {
            assertTrue(rows.next());
            assertNumbers(rows.getArray(1));
            assertNumbers(rows.getObject(1));
            assertNumbers(rows.getObject(1, Array.class));

            Array raw = assertInstanceOf(Array.class, rows.getArray(2));
            try {
                assertEquals("7", raw.toString());
                assertPsqlState("02000", raw::getBaseTypeName);
            } finally {
                raw.free();
            }
            assertPsqlState("22023", () -> rows.getObject(2, Array.class));
        }
    }

    @Test
    void enumColumn(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            stmt.executeUpdate("CREATE TYPE mood AS ENUM ('ok')");
            try (ResultSet rows = stmt.executeQuery("SELECT 'ok'::mood")) {
                assertTrue(rows.next());
                assertValue("ok", rows.getObject(1));
            }
        }
    }

    @Test
    void nullValues(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(
                        "SELECT NULL::int4, NULL::int4[], NULL::text, NULL::bytea, 7::int4")) {
            assertTrue(rows.next());
            assertReadNull(rows, rows.getObject(1));
            assertReadNull(rows, rows.getObject(2));
            assertReadNull(rows, rows.getObject(3));
            assertReadNull(rows, rows.getObject(4));
            assertEquals(7, rows.getObject(5));
            assertFalse(rows.wasNull());

            assertReadNull(rows, rows.getObject(1, Integer.class));
            assertReadNull(rows, rows.getObject(3, String.class));
            assertReadNull(rows, rows.getObject(4, byte[].class));
            assertPsqlState("22023", () -> rows.getObject(1, Long.class));
            assertPsqlState("22023", () -> rows.getObject(1, Object.class));
            assertPsqlState("22023", () -> rows.getObject(1, Instant.class));
            for (Class<?> type : List.of(LocalDate.class, LocalTime.class, LocalDateTime.class,
                    OffsetDateTime.class, OffsetTime.class, UUID.class, InetAddress.class)) {
                assertReadNull(rows, rows.getObject(1, type));
            }

            assertEquals(7, rows.getObject(5));
            assertFalse(rows.wasNull());
            assertReadNull(rows, rows.getArray(1));
            assertReadNull(rows, rows.getArray(2));
            assertEquals(7, rows.getObject(5));
            assertFalse(rows.wasNull());
            assertReadNull(rows, rows.getObject(2, Array.class));
            assertPsqlState("22023", () -> rows.getObject(1, Array.class));
        }
    }

    @Test
    void typeMaps(TestDatabase db) throws SQLException {
        Map<String, Class<?>> map = Map.of("int4", Integer.class);
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 7::int4, NULL::int4")) {
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> rows.getObject(1, map));
            assertTrue(rows.next());
            assertEquals(7, rows.getObject(1, (Map<String, Class<?>>) null));
            assertEquals(7, rows.getObject(1, Map.of()));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> rows.getObject(2, map));
        }
    }

    @Test
    void byLabel(TestDatabase db) throws SQLException {
        Map<String, Class<?>> map = Map.of("int4", Integer.class);
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("""
                        SELECT 7::int4 AS plain, 8::int4 AS mapped, 9::int4 AS typed,
                               '{1,2}'::int4[] AS numbers, NULL::int4 AS absent
                        """)) {
            assertTrue(rows.next());
            assertEquals(7, rows.getObject("PlAiN"));
            assertEquals(8, rows.getObject("mapped", Map.of()));
            assertEquals(Integer.valueOf(9), rows.getObject("typed", Integer.class));
            assertNumbers(rows.getArray("numbers"));
            assertFalse(rows.wasNull());
            assertReadNull(rows, rows.getObject("absent"));
            assertPsqlState("22023", () -> rows.getObject("typed", Long.class));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> rows.getObject("mapped", map));
            assertPsqlState("42703", () -> rows.getObject("missing", map));
        }
    }

    @Test
    void closed(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            ResultSet rows = stmt.executeQuery("SELECT 7::int4 AS number");
            try (rows) {
                assertTrue(rows.next());
            }
            assertPsqlState("55000", () -> rows.getObject(1));
            assertPsqlState("55000", () -> rows.getObject("number", Integer.class));
            assertPsqlState("55000", () -> rows.getObject(1, Map.of("int4", Integer.class)));
        }
    }

    @Test
    void noCurrentRow(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 7::int4 AS number")) {
            assertPsqlState("24000", () -> rows.getObject(1));
            assertPsqlState("24000", () -> rows.getObject("number", Integer.class));
            assertPsqlState("42703", () -> rows.getObject("missing"));
            assertTrue(rows.next());
            assertPsqlState("22023", () -> rows.getObject(2));
            assertFalse(rows.next());
            assertPsqlState("24000", () -> rows.getObject(1));
            assertPsqlState("24000", () -> rows.getObject("number", Integer.class));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void featureColumns(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("""
                        SELECT '<root/>'::xml, NULL::xml, 7::int4, '\\x0001ff'::bytea, 7::int8
                        """)) {
            assertTrue(rows.next());
            assertEquals("<root/>",
                    assertInstanceOf(SQLXML.class, rows.getObject(1)).getString());
            assertEquals("<root/>",
                    assertInstanceOf(SQLXML.class, rows.getObject(1, SQLXML.class)).getString());
            assertReadNull(rows, rows.getObject(2));
            assertEquals(7, rows.getObject(3));
            assertFalse(rows.wasNull());
            assertReadNull(rows, rows.getObject(2, SQLXML.class));
            assertPsqlState("22023", () -> rows.getObject(3, SQLXML.class));
            assertPsqlState("22003", () -> rows.getObject(4, Blob.class));
            assertInstanceOf(Clob.class, rows.getObject(5, Clob.class));
            assertPsqlState("22023", () -> rows.getObject(3, Blob.class));
            assertPsqlState("22023", () -> rows.getObject(3, Clob.class));
            SQLException nullClass = assertPsqlState("22023",
                    () -> rows.getObject(0, (Class<?>) null));
            assertEquals("Invalid value for type: null.", nullClass.getMessage());
            assertPsqlState("42703", () -> rows.getObject("missing", (Class<?>) null));
        }
    }

    @Test
    void uuidClass(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("""
                        SELECT 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11'::uuid AS valued,
                               NULL::uuid AS absent
                        """)) {
            assertTrue(rows.next());
            assertEquals(UUID.fromString("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"),
                    rows.getObject(1, UUID.class));
            assertReadNull(rows, rows.getObject(2, UUID.class));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void uuidClassRejected(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("""
                        SELECT true AS b, 7::int4 AS n, 'plain'::text AS t,
                               '{1,2}'::int4[] AS a
                        """)) {
            assertTrue(rows.next());
            assertPsqlState("22023", () -> rows.getObject(1, UUID.class));
            assertPsqlState("22023", () -> rows.getObject(2, UUID.class));
            assertPsqlState("22023", () -> rows.getObject(3, UUID.class));
            assertPsqlState("22023", () -> rows.getObject(4, UUID.class));
        }
    }

    private static void assertValue(Object expected, Object value) {
        assertNotNull(value);
        assertEquals(expected.getClass(), value.getClass());
        assertEquals(expected, value);
    }

    private static void assertNumbers(Object value) throws SQLException {
        Array array = assertInstanceOf(Array.class, value);
        try {
            assertEquals("int4", array.getBaseTypeName());
            assertEquals(Types.INTEGER, array.getBaseType());
            assertArrayEquals(new Integer[] {1, 2},
                    assertInstanceOf(Integer[].class, array.getArray()));
        } finally {
            array.free();
        }
    }

    private static void assertReadNull(ResultSet rows, Object value) throws SQLException {
        assertTrue(rows.wasNull());
        assertNull(value);
    }

    private static SQLException assertPsqlState(String state, Executable call) {
        SQLException error = assertSqlState(state, call);
        assertEquals("PSQLException", error.getClass().getSimpleName());
        return error;
    }
}
