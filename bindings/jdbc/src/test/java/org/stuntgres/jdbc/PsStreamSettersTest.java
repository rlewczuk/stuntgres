package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.ByteArrayInputStream;
import java.io.StringReader;
import java.nio.charset.StandardCharsets;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class PsStreamSettersTest {
    @Test
    void binaryStreams(TestDatabase db) throws SQLException {
        byte[] bytes = {0, 1, (byte) 255};
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setBinaryStream(1, new ByteArrayInputStream(bytes));
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertArrayEquals(bytes, rows.getBytes(1));
                    assertFalse(rows.wasNull());
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setBinaryStream(1, new ByteArrayInputStream(bytes), bytes.length);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertArrayEquals(bytes, rows.getBytes(1));
                    assertFalse(rows.wasNull());
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setBinaryStream(1, new ByteArrayInputStream(bytes),
                        (long) bytes.length);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertArrayEquals(bytes, rows.getBytes(1));
                    assertFalse(rows.wasNull());
                    assertFalse(rows.next());
                }
            }
        }
    }

    @Test
    void characterStreams(TestDatabase db) throws SQLException {
        String text = "a\u017c\u20ac";
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setCharacterStream(1, new StringReader(text), 3);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals(text, rows.getString(1));
                    assertFalse(rows.wasNull());
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setCharacterStream(1, new StringReader(text));
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals(text, rows.getString(1));
                    assertFalse(rows.wasNull());
                    assertFalse(rows.next());
                }
            }
        }
    }

    @Test
    @Deprecated
    void asciiAndUnicode(TestDatabase db) throws SQLException {
        byte[] bytes = "abc".getBytes(StandardCharsets.UTF_8);
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setAsciiStream(1, new ByteArrayInputStream(bytes), 3);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals("abc", rows.getString(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
                statement.setUnicodeStream(1, new ByteArrayInputStream(bytes), 3);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals("abc", rows.getString(1));
                    assertFalse(rows.next());
                }
            }
        }
    }

    @Test
    void shortStream(TestDatabase db) throws SQLException {
        byte[] bytes = {1, 2, 3};
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
            assertPsqlState("22023", () -> {
                statement.setBinaryStream(1, new ByteArrayInputStream(bytes), 5);
                statement.executeQuery();
            });
        }
    }

    @Test
    void nullStream(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
            statement.setBinaryStream(1, null, 0);
            try (ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                assertNull(rows.getObject(1));
                assertTrue(rows.wasNull());
                assertNull(rows.getBytes(1));
                assertTrue(rows.wasNull());
                assertEquals("bytea", rows.getMetaData().getColumnTypeName(1));
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void rejectedForms(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> statement.setAsciiStream(1, new ByteArrayInputStream(new byte[] {1})));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> statement.setAsciiStream(1,
                            new ByteArrayInputStream(new byte[] {1}), 3L));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> statement.setCharacterStream(1, new StringReader("abc"), 3L));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> statement.setNCharacterStream(1, new StringReader("abc")));
        }
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}
