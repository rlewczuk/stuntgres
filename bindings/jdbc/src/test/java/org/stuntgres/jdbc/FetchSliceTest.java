package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.PreparedStatement;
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
    private static final String FOUR_ROWS = "SELECT g FROM generate_series(1, 4) g";
    private static final String DIVISION = "SELECT 1 / (4 - g) FROM generate_series(1, 5) g";
    private static final String PARAMETERIZED_ROWS = "SELECT g FROM generate_series(1, ?) g";
    private static final String SELECT_42 = "SELECT 42";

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

    @Test
    void slicedPosition(TestDatabase db) throws SQLException {
        // The record's values: before-first, row 1, row 2, row 5 last, then after-last.
        // Rows 3 and 4 are derived from RsCore's slicing rules; reference mode
        // (pgjdbc 42.7.13 against PostgreSQL 18.6) is the oracle for them (R11).
        assertSlicedPositions(db, FIVE_ROWS, new Position(true, false, false, false, 0),
                new Position(false, true, false, false, 1),
                // isLast() on row 2 spends the first look-ahead and fetches rows 3-4.
                new Position(false, false, false, false, 2),
                new Position(false, false, false, false, 3),
                // isLast() on row 4 spends the look-ahead Execute (RsCore.java:172-186):
                // it returns row 5, so row 4 is not last.
                new Position(false, false, false, false, 4),
                new Position(false, false, true, false, 5));
        // The final look-ahead Execute returns zero rows and completes the slice, so
        // the isLast() call on row 4 is true locally.
        assertSlicedPositions(db, FOUR_ROWS, new Position(true, false, false, false, 0),
                new Position(false, true, false, false, 1),
                new Position(false, false, false, false, 2),
                new Position(false, false, false, false, 3),
                new Position(false, false, true, false, 4));
    }

    @Test
    // Reference mode is excluded: pgjdbc 42.7.13 PgResultSet.isLast() (../src-ref/pgjdbc
    // REL42.7.13, PgResultSet.java:931-993, condition at line 956) performs a look-ahead
    // fetch whose maxRows offset is off by one: at row 3 of maxRows 3 it returns false and
    // the next next() returns the excess row 4. The record's literals are therefore
    // witnessed on this driver's clamp.
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void maxRowsClampsPortal(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            try (PreparedStatement statement =
                    connection.prepareStatement(PARAMETERIZED_ROWS)) {
                statement.setInt(1, 5);
                statement.setFetchSize(2);
                statement.setMaxRows(3);
                try (ResultSet rows = statement.executeQuery()) {
                    // The record's maxRows sequence: rows 1, 2, 3, clamped at 3.
                    assertTrue(rows.next());
                    assertEquals(1, rows.getInt(1));
                    assertTrue(rows.next());
                    assertEquals(2, rows.getInt(1));
                    assertTrue(rows.next());
                    assertEquals(3, rows.getInt(1));
                    // rowCount >= rowLimit short-circuits the look-ahead (RsCore.java:177).
                    assertTrue(rows.isLast());
                    assertFalse(rows.next());
                    assertTrue(rows.isAfterLast());
                    assertEquals(0, rows.getRow());
                }
            }
            // The clamped portal was released; the connection still serves queries.
            try (Statement statement = connection.createStatement();
                    ResultSet rows = statement.executeQuery(SELECT_42)) {
                assertTrue(rows.next());
                assertEquals(42, rows.getInt(1));
            }
            assertFalse(connection.isClosed());
            connection.rollback();
        }
    }

    private static void assertSlicedPositions(TestDatabase db, String sql, Position before,
            Position... onRows) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            try (Statement statement = connection.createStatement()) {
                statement.setFetchSize(2);
                try (ResultSet rows = statement.executeQuery(sql)) {
                    assertPosition(rows, before);
                    for (Position onRow : onRows) {
                        assertTrue(rows.next());
                        assertPosition(rows, onRow);
                    }
                    Position after = new Position(false, false, false, true, 0);
                    assertFalse(rows.next());
                    assertPosition(rows, after);
                    assertFalse(rows.next());
                    assertPosition(rows, after);
                }
            }
            connection.rollback();
        }
    }

    private record Position(boolean before, boolean first, boolean last, boolean after, int row) {
    }

    private static void assertPosition(ResultSet rows, Position expected) throws SQLException {
        assertEquals(expected, new Position(rows.isBeforeFirst(), rows.isFirst(), rows.isLast(),
                rows.isAfterLast(), rows.getRow()));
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