package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.math.BigDecimal;
import java.sql.Array;
import java.sql.Connection;
import java.sql.Date;
import java.sql.JDBCType;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.Timestamp;
import java.sql.Types;
import java.time.LocalDate;
import java.time.LocalDateTime;
import java.time.OffsetDateTime;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PGobject;

@DatabaseTest
@ReferenceToo
class PsObjectSettersTest {
    @Test
    void byClass(TestDatabase db) throws SQLException {
        BigDecimal decimal = new BigDecimal("1.50");
        byte[] bytes = {1, 2};
        Date date = Date.valueOf("2020-02-29");
        Timestamp timestamp = Timestamp.valueOf("2020-02-29 13:14:15.123456");
        LocalDate localDate = LocalDate.of(2020, 2, 29);
        LocalDateTime localDateTime = LocalDateTime.of(2020, 2, 29, 13, 14, 15);
        OffsetDateTime offsetDateTime = OffsetDateTime.parse("2020-01-02T10:11:12Z");
        UUID uuid = UUID.fromString("2f9d5a2b-1c3d-4e5f-8a9b-0c1d2e3f4a5b");
        try (Connection connection = db.connect()) {
            assertValue(Integer.valueOf(7), roundTrip(connection, "SELECT ?", 7));
            assertValue(Long.valueOf(8), roundTrip(connection, "SELECT ?", 8L));
            assertValue(decimal, roundTrip(connection, "SELECT ?", decimal));
            assertValue("x", roundTrip(connection, "SELECT ?", "x"));
            assertValue(Boolean.TRUE, roundTrip(connection, "SELECT ?", true));
            assertArrayEquals(bytes, assertInstanceOf(byte[].class,
                    roundTrip(connection, "SELECT ?", bytes)));
            assertValue(date, roundTrip(connection, "SELECT CAST(? AS date)", date));
            Timestamp readTimestamp = assertInstanceOf(Timestamp.class,
                    roundTrip(connection, "SELECT CAST(? AS timestamp)", timestamp));
            assertEquals(timestamp, readTimestamp);
            assertEquals(123_456_000, readTimestamp.getNanos());
            assertValue(date, roundTrip(connection, "SELECT ?", localDate));
            assertEquals(localDate,
                    roundTrip(connection, "SELECT ?", localDate, LocalDate.class));
            assertValue(Timestamp.valueOf("2020-02-29 13:14:15"),
                    roundTrip(connection, "SELECT ?", localDateTime));
            assertEquals(localDateTime,
                    roundTrip(connection, "SELECT ?", localDateTime, LocalDateTime.class));
            assertInstanceOf(Timestamp.class,
                    roundTrip(connection, "SELECT ?", offsetDateTime));
            assertEquals(offsetDateTime,
                    roundTrip(connection, "SELECT ?", offsetDateTime, OffsetDateTime.class));
            assertValue(uuid, roundTrip(connection, "SELECT ?", uuid));
        }
    }

    @Test
    void withTargetType(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setObject(1, "42", Types.INTEGER);
                assertValue(Integer.valueOf(42), readObject(statement));
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setObject(1, 1.239, Types.NUMERIC, 2);
                assertValue(new BigDecimal("1.24"), readObject(statement));
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setObject(1, 1.239, Types.NUMERIC);
                assertValue(new BigDecimal("1.239"), readObject(statement));
            }
        }
    }

    @Test
    void nullObject(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement =
                    connection.prepareStatement("SELECT CAST(? AS int4)")) {
                statement.setObject(1, null);
                assertSqlNull(statement);
            }
            try (PreparedStatement statement =
                    connection.prepareStatement("SELECT CAST(? AS int4)")) {
                statement.setObject(1, null, Types.INTEGER);
                assertSqlNull(statement);
            }
        }
    }

    @Test
    void unsupportedClass(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
            assertSqlState("07006", () -> statement.setObject(1, new Object()));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void sqlTypeForms(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                        () -> statement.setObject(1, 1, JDBCType.INTEGER));
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                        () -> statement.setObject(1, 1, JDBCType.INTEGER, 0));
            }
        }
    }

    @Test
    void arrays(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE ps_object_setters_array (v int4[])");
            Array array = connection.createArrayOf("int4", new Integer[] {1, 2});
            try {
                try (PreparedStatement statement = connection.prepareStatement(
                        "INSERT INTO ps_object_setters_array (v) VALUES (?)")) {
                    statement.setArray(1, array);
                    assertEquals(1, statement.executeUpdate());
                }
            } finally {
                array.free();
            }
            try (PreparedStatement statement =
                    connection.prepareStatement("SELECT v FROM ps_object_setters_array")) {
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertArray(rows.getArray(1), "{1,2}", new Integer[] {1, 2});
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setObject(1, new int[] {3, 4});
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertArray(rows.getObject(1), "{3,4}", new Integer[] {3, 4});
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement(
                    "SELECT CAST(? AS int4[]) IS NULL")) {
                statement.setArray(1, null);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertTrue(rows.getBoolean(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement =
                    connection.prepareStatement("SELECT CAST(? AS int4[])")) {
                statement.setArray(1, null);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertNull(rows.getArray(1));
                    assertTrue(rows.wasNull());
                    assertFalse(rows.next());
                }
            }
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void pgObject(TestDatabase db) throws SQLException {
        PGobject json = new PGobject();
        json.setType("json");
        json.setValue("{\"a\":1}");
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE ps_object_setters_json (j json)");
            try (PreparedStatement statement = connection.prepareStatement(
                    "INSERT INTO ps_object_setters_json (j) VALUES (?)")) {
                statement.setObject(1, json);
                assertEquals(1, statement.executeUpdate());
            }
            try (PreparedStatement statement = connection.prepareStatement(
                    "SELECT j::text, j FROM ps_object_setters_json")) {
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals("{\"a\":1}", rows.getString(1));
                    PGobject read = assertInstanceOf(PGobject.class, rows.getObject(2));
                    assertEquals("json", read.getType());
                    assertEquals("{\"a\":1}", read.getValue());
                    assertFalse(rows.next());
                }
            }
        }
    }

    private static Object roundTrip(Connection connection, String sql, Object value)
            throws SQLException {
        try (PreparedStatement statement = connection.prepareStatement(sql)) {
            statement.setObject(1, value);
            return readObject(statement);
        }
    }

    private static Object roundTrip(Connection connection, String sql, Object value,
            Class<?> type) throws SQLException {
        try (PreparedStatement statement = connection.prepareStatement(sql)) {
            statement.setObject(1, value);
            try (ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                Object actual = rows.getObject(1, type);
                assertFalse(rows.wasNull());
                assertFalse(rows.next());
                return actual;
            }
        }
    }

    private static Object readObject(PreparedStatement statement) throws SQLException {
        try (ResultSet rows = statement.executeQuery()) {
            assertTrue(rows.next());
            Object actual = rows.getObject(1);
            assertFalse(rows.wasNull());
            assertFalse(rows.next());
            return actual;
        }
    }

    private static void assertSqlNull(PreparedStatement statement) throws SQLException {
        try (ResultSet rows = statement.executeQuery()) {
            assertTrue(rows.next());
            assertNull(rows.getObject(1));
            assertTrue(rows.wasNull());
            assertFalse(rows.next());
        }
    }

    private static void assertArray(Object value, String text, Integer[] expected)
            throws SQLException {
        Array array = assertInstanceOf(Array.class, value);
        try {
            assertEquals("int4", array.getBaseTypeName());
            assertEquals(text, array.toString());
            assertArrayEquals(expected, assertInstanceOf(Integer[].class, array.getArray()));
        } finally {
            array.free();
        }
    }

    private static void assertValue(Object expected, Object actual) {
        assertNotNull(actual);
        assertEquals(expected.getClass(), actual.getClass());
        assertEquals(expected, actual);
    }
}
