package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.math.BigDecimal;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class PsBasicSettersTest {
    @Test
    void roundTrips(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setInt(1, 7);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals(7, rows.getInt(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setLong(1, 8L);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals(8L, rows.getLong(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setShort(1, (short) 9);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals((short) 9, rows.getShort(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setByte(1, (byte) 10);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals((byte) 10, rows.getByte(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setBoolean(1, true);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertTrue(rows.getBoolean(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setDouble(1, 1.5);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals(1.5, rows.getDouble(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setFloat(1, 1.5f);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals(1.5f, rows.getFloat(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setBigDecimal(1, new BigDecimal("1.50"));
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals(new BigDecimal("1.50"), rows.getBigDecimal(1));
                    assertEquals(2, rows.getBigDecimal(1).scale());
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setString(1, "x'y");
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals("x'y", rows.getString(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setBytes(1, new byte[] {1, 2});
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertArrayEquals(new byte[] {1, 2}, rows.getBytes(1));
                    assertFalse(rows.next());
                }
            }
        }
    }

    @Test
    void typeOfParameter(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement = connection.prepareStatement(
                    "SELECT pg_typeof(?)::text")) {
                statement.setInt(1, 7);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals("integer", rows.getString(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement(
                    "SELECT pg_typeof(?)::text")) {
                statement.setLong(1, 8L);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals("bigint", rows.getString(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement(
                    "SELECT pg_typeof(?)::text")) {
                statement.setBigDecimal(1, new BigDecimal("1.50"));
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals("numeric", rows.getString(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement(
                    "SELECT pg_typeof(?)::text")) {
                statement.setString(1, "x");
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals("character varying", rows.getString(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement(
                    "SELECT pg_typeof(?)::text")) {
                statement.setBytes(1, new byte[] {1});
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals("bytea", rows.getString(1));
                    assertFalse(rows.next());
                }
            }
        }
    }

    @Test
    void setNull(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setNull(1, Types.INTEGER);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertNull(rows.getObject(1));
                    assertTrue(rows.wasNull());
                    assertFalse(rows.next());
                }
            }
            update(connection, "CREATE TYPE mood AS ENUM ('sad', 'ok', 'happy')");
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                assertDoesNotThrow(() -> statement.setNull(1, Types.OTHER, "mood"));
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertNull(rows.getString(1));
                    assertTrue(rows.wasNull());
                    assertFalse(rows.next());
                }
            }
        }
    }

    @Test
    void nullObjects(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setString(1, null);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertNull(rows.getString(1));
                    assertTrue(rows.wasNull());
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setBigDecimal(1, null);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertNull(rows.getBigDecimal(1));
                    assertTrue(rows.wasNull());
                    assertFalse(rows.next());
                }
            }
        }
    }

    @Test
    void stringtypeUnspecified(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("stringtype", "unspecified");
        try (Connection connection = db.connect(properties);
                PreparedStatement statement = connection.prepareStatement("SELECT ? + 1")) {
            statement.setString(1, "41");
            try (ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                assertEquals(42, rows.getInt(1));
                assertFalse(rows.next());
            }
        }
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT ? + 1")) {
            statement.setString(1, "41");
            assertPsqlState("42883", statement::executeQuery);
        }
    }

    @Test
    void nulInAString(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
            assertDoesNotThrow(() -> statement.setString(1, "a\u0000b"));
            assertPsqlState("22021", statement::executeQuery);
        }
    }

    @Test
    void reuse(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
            statement.setInt(1, 7);
            try (ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                assertEquals(7, rows.getInt(1));
                assertFalse(rows.next());
            }
            statement.setInt(1, 8);
            try (ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                assertEquals(8, rows.getInt(1));
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void badIndex(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
            assertAll(
                    () -> assertPsqlState("22023", () -> statement.setInt(0, 1)),
                    () -> assertPsqlState("22023", () -> statement.setInt(2, 1)));
        }
    }

    @Test
    void insertAndRead(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE ps_basic_setters (i integer, s varchar(20))");
            try (PreparedStatement statement = connection.prepareStatement(
                    "INSERT INTO ps_basic_setters (i, s) VALUES (?, ?)")) {
                statement.setInt(1, 11);
                statement.setString(2, "x'y");
                assertEquals(1, statement.executeUpdate());
            }
            try (PreparedStatement statement = connection.prepareStatement(
                    "SELECT i, s FROM ps_basic_setters");
                    ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                assertEquals(11, rows.getInt(1));
                assertEquals("x'y", rows.getString(2));
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void closedStatement(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PreparedStatement statement = connection.prepareStatement("SELECT 1");
            statement.close();
            assertPsqlState("55000", () -> statement.setInt(1, 1));
        }
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}