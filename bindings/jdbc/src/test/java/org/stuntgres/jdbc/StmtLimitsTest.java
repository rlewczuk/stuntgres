package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class StmtLimitsTest {
    private static final String SERIES = "SELECT generate_series(1, 5)";

    @Test
    void maxRows(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            assertEquals(0, stmt.getMaxRows());
            stmt.executeUpdate("CREATE TABLE limit_rows (v integer)");
            stmt.setMaxRows(2);
            assertEquals(2, stmt.getMaxRows());
            assertPsqlState("22023", () -> stmt.setMaxRows(-1));
            assertEquals(2, stmt.getMaxRows());
            try (ResultSet rows = stmt.executeQuery(SERIES)) {
                assertSeries(rows, 2);
            }
            assertEquals(5, stmt.executeUpdate("INSERT INTO limit_rows " + SERIES));
            stmt.setMaxRows(0);
            assertEquals(0, stmt.getMaxRows());
            try (ResultSet rows = stmt.executeQuery(SERIES)) {
                assertSeries(rows, 5);
            }
        }
    }

    @Test
    void maxRowsAndScrolling(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement(
                ResultSet.TYPE_SCROLL_INSENSITIVE, ResultSet.CONCUR_READ_ONLY)) {
            stmt.setMaxRows(2);
            try (ResultSet rows = stmt.executeQuery(SERIES)) {
                assertTrue(rows.last());
                assertEquals(2, rows.getRow());
                assertEquals(2, rows.getInt(1));
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void maxFieldSize(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            assertEquals(0, stmt.getMaxFieldSize());
            stmt.setMaxFieldSize(3);
            assertEquals(3, stmt.getMaxFieldSize());
            assertPsqlState("22023", () -> stmt.setMaxFieldSize(-1));
            assertEquals(3, stmt.getMaxFieldSize());
            try (ResultSet rows = stmt.executeQuery("SELECT 'abcdef'::text, 'abcdef'::varchar,"
                    + " 'abcdef'::name, 123456, 'abcdef'::bytea")) {
                assertTrue(rows.next());
                assertEquals("abc", rows.getString(1));
                assertEquals("abc", rows.getString(2));
                assertEquals("abc", rows.getString(3));
                assertEquals("123456", rows.getString(4));
                assertArrayEquals(new byte[] {'a', 'b', 'c'}, rows.getBytes(5));
                assertEquals("abc", rows.getObject(1));
            }
        }
    }

    @Test
    void fetchSize(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            assertEquals(0, stmt.getFetchSize());
            stmt.setFetchSize(2);
            assertEquals(2, stmt.getFetchSize());
            assertPsqlState("22023", () -> stmt.setFetchSize(-1));
            assertEquals(2, stmt.getFetchSize());
            try (ResultSet rows = stmt.executeQuery(SERIES)) {
                assertEquals(2, rows.getFetchSize());
                assertSeries(rows, 5);
            }
        }
    }

    @Test
    void fetchDirection(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement(
                ResultSet.TYPE_SCROLL_INSENSITIVE, ResultSet.CONCUR_READ_ONLY)) {
            assertEquals(ResultSet.FETCH_FORWARD, stmt.getFetchDirection());
            for (int direction : new int[] {ResultSet.FETCH_FORWARD, ResultSet.FETCH_REVERSE,
                    ResultSet.FETCH_UNKNOWN}) {
                stmt.setFetchDirection(direction);
                assertEquals(direction, stmt.getFetchDirection());
            }
            assertPsqlState("22023", () -> stmt.setFetchDirection(9999));
            assertEquals(ResultSet.FETCH_UNKNOWN, stmt.getFetchDirection());
        }
    }

    @Test
    void escapeProcessingOff(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            assertQuotedEscape(stmt);
            stmt.setEscapeProcessing(false);
            assertQuotedEscape(stmt);
            assertPsqlState("42601", () -> stmt.execute("SELECT {fn abs(-1)}"));
            stmt.setEscapeProcessing(true);
            try (ResultSet rows = stmt.executeQuery("SELECT {fn abs(-1)}")) {
                assertTrue(rows.next());
                assertEquals(1, rows.getInt(1));
            }
        }
    }

    @Test
    void cursorName(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.setCursorName("limit_cursor");
            try (ResultSet rows = stmt.executeQuery("SELECT 13")) {
                assertTrue(rows.next());
                assertEquals(13, rows.getInt(1));
            }
        }
    }

    @Test
    void poolable(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            assertFalse(stmt.isPoolable());
            stmt.setPoolable(true);
            assertTrue(stmt.isPoolable());
            stmt.setPoolable(false);
            assertFalse(stmt.isPoolable());
        }
    }

    @Test
    void closeOnCompletionWithOneResult(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            assertFalse(stmt.isCloseOnCompletion());
            stmt.closeOnCompletion();
            assertTrue(stmt.isCloseOnCompletion());
            assertFalse(stmt.isClosed());
            ResultSet rows = stmt.executeQuery("SELECT 17");
            assertFalse(stmt.isClosed());
            rows.close();
            assertTrue(stmt.isClosed());
        }
    }

    @Test
    void closeOnCompletionWithTwoResults(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.closeOnCompletion();
            assertTrue(stmt.execute("SELECT 19; SELECT 23"));
            ResultSet first = stmt.getResultSet();
            assertTrue(stmt.getMoreResults(Statement.KEEP_CURRENT_RESULT));
            ResultSet second = stmt.getResultSet();
            first.close();
            assertFalse(stmt.isClosed());
            assertTrue(second.next());
            assertEquals(23, second.getInt(1));
            second.close();
            assertTrue(stmt.isClosed());
        }
    }

    @Test
    void closeOnCompletionDoesNotCloseOnUpdateCount(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.executeUpdate("CREATE TABLE completion_counts (v integer)");
            stmt.closeOnCompletion();
            assertEquals(1, stmt.executeUpdate("INSERT INTO completion_counts VALUES (29)"));
            assertFalse(stmt.isClosed());
            try (ResultSet rows = stmt.executeQuery("SELECT v FROM completion_counts")) {
                assertTrue(rows.next());
                assertEquals(29, rows.getInt(1));
            }
            assertTrue(stmt.isClosed());
        }
    }

    @Test
    void typeGetters(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement ordinary = connection.createStatement();
                Statement scroll = connection.createStatement(ResultSet.TYPE_SCROLL_INSENSITIVE,
                        ResultSet.CONCUR_UPDATABLE)) {
            assertEquals(ResultSet.TYPE_FORWARD_ONLY, ordinary.getResultSetType());
            assertEquals(ResultSet.CONCUR_READ_ONLY, ordinary.getResultSetConcurrency());
            assertEquals(ResultSet.CLOSE_CURSORS_AT_COMMIT, ordinary.getResultSetHoldability());
            assertEquals(ResultSet.TYPE_SCROLL_INSENSITIVE, scroll.getResultSetType());
            assertEquals(ResultSet.CONCUR_UPDATABLE, scroll.getResultSetConcurrency());
        }
    }

    @Test
    @Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
    void closedStatementCheckedCalls(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            Statement stmt = connection.createStatement();
            stmt.close();
            assertAll(
                    () -> assertPsqlState("55000", stmt::getMaxRows),
                    () -> assertPsqlState("55000", () -> stmt.setMaxRows(1)),
                    () -> assertPsqlState("55000", () -> stmt.setMaxFieldSize(1)),
                    () -> assertPsqlState("55000", () -> stmt.setEscapeProcessing(false)),
                    () -> assertPsqlState("55000", () -> stmt.setCursorName("limit_cursor")),
                    () -> assertPsqlState("55000", () -> stmt.setFetchSize(1)),
                    () -> assertPsqlState("55000", () -> stmt.setPoolable(true)),
                    () -> assertPsqlState("55000", stmt::isPoolable));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void closedStatementBindingChecksRemainingCalls(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            Statement stmt = connection.createStatement();
            stmt.close();
            assertAll(
                    () -> assertBindingClosed(stmt::getMaxFieldSize),
                    () -> assertBindingClosed(() -> stmt.setFetchDirection(ResultSet.FETCH_REVERSE)),
                    () -> assertBindingClosed(stmt::getFetchDirection),
                    () -> assertBindingClosed(stmt::getFetchSize),
                    () -> assertBindingClosed(stmt::getResultSetConcurrency),
                    () -> assertBindingClosed(stmt::getResultSetType),
                    () -> assertBindingClosed(stmt::getResultSetHoldability),
                    () -> assertBindingClosed(stmt::closeOnCompletion),
                    () -> assertBindingClosed(stmt::isCloseOnCompletion));
        }
    }

    @Test
    @Modes(Mode.REFERENCE)
    void closedStatementReferenceRetainsState(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            Statement stmt = connection.createStatement(ResultSet.TYPE_SCROLL_INSENSITIVE,
                    ResultSet.CONCUR_UPDATABLE, ResultSet.HOLD_CURSORS_OVER_COMMIT);
            stmt.setMaxFieldSize(7);
            stmt.setFetchDirection(ResultSet.FETCH_REVERSE);
            stmt.setFetchSize(3);
            stmt.close();

            assertEquals(7, stmt.getMaxFieldSize());
            assertEquals(ResultSet.FETCH_REVERSE, stmt.getFetchDirection());
            assertEquals(3, stmt.getFetchSize());
            assertEquals(ResultSet.TYPE_SCROLL_INSENSITIVE, stmt.getResultSetType());
            assertEquals(ResultSet.CONCUR_UPDATABLE, stmt.getResultSetConcurrency());
            assertEquals(ResultSet.HOLD_CURSORS_OVER_COMMIT, stmt.getResultSetHoldability());
            assertFalse(stmt.isCloseOnCompletion());
            stmt.setFetchDirection(ResultSet.FETCH_UNKNOWN);
            assertEquals(ResultSet.FETCH_UNKNOWN, stmt.getFetchDirection());
            assertPsqlState("22023", () -> stmt.setFetchDirection(9999));
            assertEquals(ResultSet.FETCH_UNKNOWN, stmt.getFetchDirection());
            stmt.closeOnCompletion();
            assertTrue(stmt.isCloseOnCompletion());
            assertTrue(stmt.isClosed());
        }
    }

    private static void assertSeries(ResultSet rows, int count) throws SQLException {
        for (int value = 1; value <= count; value++) {
            assertTrue(rows.next());
            assertEquals(value, rows.getInt(1));
        }
        assertFalse(rows.next());
    }

    private static void assertQuotedEscape(Statement stmt) throws SQLException {
        assertTrue(stmt.execute("SELECT '{fn abs(-1)}'"));
        try (ResultSet rows = stmt.getResultSet()) {
            assertTrue(rows.next());
            assertEquals("{fn abs(-1)}", rows.getString(1));
        }
    }

    private static void assertBindingClosed(Executable call) {
        assertEquals("This statement has been closed.", assertPsqlState("55000", call).getMessage());
    }

    private static SQLException assertPsqlState(String state, Executable call) {
        SQLException exception = assertSqlState(state, call);
        assertEquals("PSQLException", exception.getClass().getSimpleName());
        return exception;
    }
}