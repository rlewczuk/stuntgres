package org.stuntgres.jdbc;

import static java.sql.ResultSet.TYPE_SCROLL_INSENSITIVE;
import static java.sql.Statement.RETURN_GENERATED_KEYS;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** Generated keys of prepared statements: cursor shape, identity and batch capture. */
@DatabaseTest
@ReferenceToo
class PreparedKeysTest {
    private static final String CREATE = "CREATE TEMP TABLE k (id serial PRIMARY KEY, v int)";
    private static final String INSERT = "INSERT INTO k(v) VALUES (?)";

    @Test
    void allColumns(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, CREATE);
            try (PreparedStatement statement =
                    connection.prepareStatement(INSERT, RETURN_GENERATED_KEYS)) {
                statement.setInt(1, 7);
                assertEquals(1, statement.executeUpdate());
                try (ResultSet keys = statement.getGeneratedKeys()) {
                    assertSame(keys, statement.getGeneratedKeys());
                    var columns = keys.getMetaData();
                    assertEquals(2, columns.getColumnCount());
                    assertEquals("id", columns.getColumnLabel(1));
                    assertEquals("v", columns.getColumnLabel(2));
                    assertEquals(Types.INTEGER, columns.getColumnType(1));
                    assertEquals(Types.INTEGER, columns.getColumnType(2));
                    assertSame(statement, keys.getStatement());
                    assertTrue(keys.next());
                    assertEquals(1, keys.getInt(1));
                    assertEquals(7, keys.getInt(2));
                    assertFalse(keys.next());
                }
            }
        }
    }

    @Test
    void namedColumns(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, CREATE);
            try (PreparedStatement statement =
                    connection.prepareStatement(INSERT, new String[] {"id"})) {
                statement.setInt(1, 8);
                assertEquals(1, statement.executeUpdate());
                try (ResultSet keys = statement.getGeneratedKeys()) {
                    var columns = keys.getMetaData();
                    assertEquals(1, columns.getColumnCount());
                    assertEquals("id", columns.getColumnLabel(1));
                    assertEquals(Types.INTEGER, columns.getColumnType(1));
                    assertTrue(keys.next());
                    assertEquals(1, keys.getInt(1));
                    assertFalse(keys.next());
                }
            }
        }
    }

    @Test
    void reExecution(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, CREATE);
            try (PreparedStatement statement =
                    connection.prepareStatement(INSERT, RETURN_GENERATED_KEYS)) {
                statement.setInt(1, 9);
                assertEquals(1, statement.executeUpdate());
                ResultSet first = statement.getGeneratedKeys();
                assertTrue(first.next());
                assertEquals(1, first.getInt(1));
                assertEquals(9, first.getInt(2));
                statement.setInt(1, 10);
                assertEquals(1, statement.executeUpdate());
                assertTrue(first.isClosed());
                try (ResultSet second = statement.getGeneratedKeys()) {
                    assertNotSame(first, second);
                    assertEquals(2, second.getMetaData().getColumnCount());
                    assertTrue(second.next());
                    assertEquals(2, second.getInt(1));
                    assertEquals(10, second.getInt(2));
                    assertFalse(second.next());
                }
            }
        }
    }

    @Test
    void batchKeys(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, CREATE);
            try (PreparedStatement statement =
                    connection.prepareStatement(INSERT, RETURN_GENERATED_KEYS)) {
                for (int value = 1; value <= 3; value++) {
                    statement.setInt(1, value);
                    statement.addBatch();
                }
                assertArrayEquals(new int[] {1, 1, 1}, statement.executeBatch());
                ResultSet keys = statement.getGeneratedKeys();
                assertSame(keys, statement.getGeneratedKeys());
                for (int id = 1; id <= 3; id++) {
                    assertTrue(keys.next());
                    assertEquals(id, keys.getInt(1));
                    assertEquals(id, keys.getInt(2));
                }
                assertFalse(keys.next());
                for (int value = 4; value <= 6; value++) {
                    statement.setInt(1, value);
                    statement.addBatch();
                }
                assertArrayEquals(new int[] {1, 1, 1}, statement.executeBatch());
                assertTrue(keys.isClosed());
                try (ResultSet second = statement.getGeneratedKeys()) {
                    assertEquals(2, second.getMetaData().getColumnCount());
                    for (int id = 4; id <= 6; id++) {
                        assertTrue(second.next());
                        assertEquals(id, second.getInt(1));
                        assertEquals(id, second.getInt(2));
                    }
                    assertFalse(second.next());
                }
            }
        }
    }

    @Test
    void noKeys(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, CREATE);
            try (PreparedStatement statement = connection.prepareStatement(INSERT)) {
                statement.setInt(1, 11);
                assertEquals(1, statement.executeUpdate());
                try (ResultSet first = statement.getGeneratedKeys();
                        ResultSet second = statement.getGeneratedKeys()) {
                    assertEquals(0, first.getMetaData().getColumnCount());
                    assertFalse(first.next());
                    assertEquals(0, second.getMetaData().getColumnCount());
                    assertFalse(second.next());
                    assertNotSame(first, second);
                }
            }
        }
    }

    // JDBC-CORE 8.3 key cursors are scroll-insensitive; pgjdbc returns TYPE_FORWARD_ONLY.
    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void keyCursorTypes(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, CREATE);
            try (PreparedStatement statement =
                    connection.prepareStatement(INSERT, RETURN_GENERATED_KEYS)) {
                statement.setInt(1, 7);
                assertEquals(1, statement.executeUpdate());
                try (ResultSet keys = statement.getGeneratedKeys()) {
                    assertEquals(TYPE_SCROLL_INSENSITIVE, keys.getType());
                    assertEquals(ResultSet.CONCUR_READ_ONLY, keys.getConcurrency());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement(INSERT)) {
                statement.setInt(1, 8);
                assertEquals(1, statement.executeUpdate());
                try (ResultSet first = statement.getGeneratedKeys();
                        ResultSet second = statement.getGeneratedKeys()) {
                    assertEquals(TYPE_SCROLL_INSENSITIVE, first.getType());
                    assertEquals(ResultSet.CONCUR_READ_ONLY, first.getConcurrency());
                    assertEquals(0, first.getMetaData().getColumnCount());
                    assertEquals(TYPE_SCROLL_INSENSITIVE, second.getType());
                    assertEquals(ResultSet.CONCUR_READ_ONLY, second.getConcurrency());
                }
            }
        }
    }

    @Test
    void executeQueryWithKeys(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, CREATE);
            try (PreparedStatement statement =
                    connection.prepareStatement(INSERT, RETURN_GENERATED_KEYS)) {
                statement.setInt(1, 5);
                assertSqlState("02000", statement::executeQuery);
                assertEquals("1", queryString(connection, "SELECT count(*) FROM k"));
                try (ResultSet keys = statement.getGeneratedKeys()) {
                    assertEquals(2, keys.getMetaData().getColumnCount());
                    assertTrue(keys.next());
                    assertEquals(1, keys.getInt(1));
                    assertEquals(5, keys.getInt(2));
                    assertFalse(keys.next());
                }
            }
        }
    }
}