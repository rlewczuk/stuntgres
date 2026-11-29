package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/**
 * Fetch size above zero, a forward-only read-only close-cursors result set and an open
 * transaction bind a statement to a server-side portal; every other shape reads the
 * result completely.
 */
@DatabaseTest
@ReferenceToo
class FetchSliceTest {
    private static final String THOUSAND_ROWS = "SELECT g FROM generate_series(1, 1000) g";
    private static final String FIVE_ROWS = "SELECT g FROM generate_series(1, 5) g";
    private static final String DIVISION = "SELECT 1 / (4 - g) FROM generate_series(1, 5) g";

    @Test
    void allRows(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            try (Statement statement = connection.createStatement()) {
                statement.setFetchSize(10);
                try (ResultSet rows = statement.executeQuery(THOUSAND_ROWS)) {
                    int expected = 1;
                    while (rows.next()) {
                        assertEquals(expected, rows.getInt(1));
                        assertEquals(expected, rows.getRow());
                        if (expected == 10) {
                            rows.setFetchSize(25);
                            assertEquals(25, rows.getFetchSize());
                        }
                        expected++;
                    }
                    assertEquals(1001, expected);
                }
            }
            connection.rollback();
        }
    }

    @Test
    void conditionsNotMet(TestDatabase db) throws SQLException {
        // Autocommit on: no portal.
        assertCompleteRead(db, true, ResultSet.TYPE_FORWARD_ONLY,
                ResultSet.CLOSE_CURSORS_AT_COMMIT, 10);
        // A scrollable result set reads completely.
        assertCompleteRead(db, false, ResultSet.TYPE_SCROLL_INSENSITIVE,
                ResultSet.CLOSE_CURSORS_AT_COMMIT, 10);
        // A holdable result set reads completely.
        assertCompleteRead(db, false, ResultSet.TYPE_FORWARD_ONLY,
                ResultSet.HOLD_CURSORS_OVER_COMMIT, 10);
        // A fetch size of zero reads completely.
        assertCompleteRead(db, false, ResultSet.TYPE_FORWARD_ONLY,
                ResultSet.CLOSE_CURSORS_AT_COMMIT, 0);
    }

    @Test
    void closeEarly(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            try (Statement statement = connection.createStatement()) {
                statement.setFetchSize(10);
                ResultSet rows = statement.executeQuery(THOUSAND_ROWS);
                for (int expected = 1; expected <= 5; expected++) {
                    assertTrue(rows.next());
                    assertEquals(expected, rows.getInt(1));
                }
                rows.close();
                assertTrue(rows.isClosed());
            }
            try (Statement statement = connection.createStatement();
                    ResultSet rows = statement.executeQuery("SELECT 42")) {
                assertTrue(rows.next());
                assertEquals(42, rows.getInt(1));
            }
            assertFalse(connection.isClosed());
            connection.rollback();
        }
    }

    @Test
    @Modes({Mode.REFERENCE, Mode.NATIVE})
    void commitClosesPortal(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            try (Statement statement = connection.createStatement()) {
                statement.setFetchSize(2);
                try (ResultSet rows = statement.executeQuery(FIVE_ROWS)) {
                    assertTrue(rows.next());
                    assertEquals(1, rows.getInt(1));
                    assertTrue(rows.next());
                    assertEquals(2, rows.getInt(1));
                    connection.commit();
                    // Fetched rows stay readable; the portal itself is gone.
                    assertEquals(2, rows.getInt(1));
                    assertSqlState("34000", rows::next);
                }
            }
            try (Statement statement = connection.createStatement();
                    ResultSet rows = statement.executeQuery("SELECT 1")) {
                assertTrue(rows.next());
                assertEquals(1, rows.getInt(1));
            }
            assertFalse(connection.isClosed());
        }
    }

    @Test
    @Modes({Mode.REFERENCE, Mode.NATIVE})
    void otherStatementBetweenFetches(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            try (Statement first = connection.createStatement();
                    Statement second = connection.createStatement()) {
                first.setFetchSize(2);
                try (ResultSet rows = first.executeQuery(FIVE_ROWS)) {
                    assertTrue(rows.next());
                    assertEquals(1, rows.getInt(1));
                    assertTrue(rows.next());
                    assertEquals(2, rows.getInt(1));
                    try (ResultSet other = second.executeQuery("SELECT 42")) {
                        assertTrue(other.next());
                        assertEquals(42, other.getInt(1));
                    }
                    assertTrue(rows.next());
                    assertEquals(3, rows.getInt(1));
                    assertTrue(rows.next());
                    assertEquals(4, rows.getInt(1));
                    assertTrue(rows.next());
                    assertEquals(5, rows.getInt(1));
                    assertFalse(rows.next());
                }
            }
            connection.rollback();
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void libpqFallback(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            try (Statement statement = connection.createStatement()) {
                statement.setFetchSize(10);
                try (ResultSet rows = statement.executeQuery(THOUSAND_ROWS)) {
                    int expected = 1;
                    while (rows.next()) {
                        assertEquals(expected, rows.getInt(1));
                        expected++;
                    }
                    assertEquals(1001, expected);
                }
                assertSqlState("22012", () -> statement.executeQuery(DIVISION));
            }
            connection.rollback();
            try (Statement statement = connection.createStatement();
                    ResultSet rows = statement.executeQuery("SELECT 1")) {
                assertTrue(rows.next());
                assertEquals(1, rows.getInt(1));
            }
            assertFalse(connection.isClosed());
        }
    }

    private static void assertCompleteRead(TestDatabase db, boolean autoCommit, int type,
            int holdability, int fetchSize) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(autoCommit);
            try (Statement statement =
                    connection.createStatement(type, ResultSet.CONCUR_READ_ONLY, holdability)) {
                statement.setFetchSize(fetchSize);
                assertSqlState("22012", () -> statement.executeQuery(DIVISION));
            }
        }
    }
}