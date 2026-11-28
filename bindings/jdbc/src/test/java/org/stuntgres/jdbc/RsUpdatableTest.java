package org.stuntgres.jdbc;

import static java.sql.ResultSet.CONCUR_READ_ONLY;
import static java.sql.ResultSet.CONCUR_UPDATABLE;
import static java.sql.ResultSet.TYPE_FORWARD_ONLY;
import static java.sql.ResultSet.TYPE_SCROLL_INSENSITIVE;
import static java.sql.ResultSet.TYPE_SCROLL_SENSITIVE;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.DatabaseMetaData;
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
class RsUpdatableTest {
    @Test
    void readOnly(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.executeUpdate("CREATE TABLE analysis_read_only (id integer PRIMARY KEY)");
            stmt.executeUpdate("INSERT INTO analysis_read_only VALUES (1)");
            try (ResultSet rows = stmt.executeQuery("SELECT * FROM analysis_read_only")) {
                assertEquals(CONCUR_READ_ONLY, rows.getConcurrency());
                assertTrue(rows.next());
                assertInvalidCursor(() -> rows.updateInt(1, 2));
                assertEquals(1, rows.getInt(1));
            }
        }
    }

    @Test
    void primaryKey(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = updatable(connection)) {
            stmt.executeUpdate("CREATE TABLE analysis_primary (id integer PRIMARY KEY)");
            try (ResultSet rows = stmt.executeQuery("SELECT * FROM analysis_primary")) {
                // pgjdbc admits the result even with no rows; only its metadata matters.
                rows.moveToInsertRow();
            }
        }
    }

    @Test
    void uniqueNotNull(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = updatable(connection)) {
            stmt.executeUpdate("""
                    CREATE TABLE analysis_unique (a integer NOT NULL, b integer NOT NULL,
                                                  UNIQUE (b, a))
                    """);
            try (ResultSet rows = stmt.executeQuery("SELECT * FROM analysis_unique")) {
                rows.moveToInsertRow();
            }
        }
    }

    @Test
    void noKey(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = updatable(connection)) {
            stmt.executeUpdate("CREATE TABLE analysis_no_key (id integer NOT NULL)");
            try (ResultSet rows = stmt.executeQuery("SELECT * FROM analysis_no_key")) {
                assertInvalidCursor(rows::moveToInsertRow);
            }
        }
    }

    @Test
    void keyNotSelected(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = updatable(connection)) {
            stmt.executeUpdate("""
                    CREATE TABLE analysis_missing_key (id integer PRIMARY KEY, value integer)
                    """);
            try (ResultSet rows = stmt.executeQuery("SELECT value FROM analysis_missing_key")) {
                assertInvalidCursor(rows::moveToInsertRow);
            }
        }
    }

    @Test
    void concurrencyReported(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = updatable(connection);
                ResultSet rows = stmt.executeQuery("SELECT 1")) {
            assertEquals(CONCUR_UPDATABLE, rows.getConcurrency());
            DatabaseMetaData metadata = connection.getMetaData();
            assertTrue(metadata.supportsResultSetConcurrency(TYPE_FORWARD_ONLY, CONCUR_UPDATABLE));
            assertTrue(metadata.supportsResultSetConcurrency(TYPE_SCROLL_INSENSITIVE,
                    CONCUR_UPDATABLE));
            assertFalse(metadata.supportsResultSetConcurrency(TYPE_SCROLL_SENSITIVE,
                    CONCUR_UPDATABLE));
        }
    }

    static Statement updatable(Connection connection) throws SQLException {
        return connection.createStatement(TYPE_FORWARD_ONLY, CONCUR_UPDATABLE);
    }

    private static void assertInvalidCursor(Executable call) {
        // The two drivers have the same exception type name in different packages.
        assertEquals("PSQLException", assertSqlState("24000", call).getClass().getSimpleName());
    }
}
