package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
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
class RsCoreTest {
    private static final String THREE_ROWS =
            "SELECT n FROM (VALUES (31), (17), (23)) AS input(n) ORDER BY n";

    @Test
    void nextOverThreeRows(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(THREE_ROWS)) {
            assertTrue(rows.next());
            assertTrue(rows.next());
            assertTrue(rows.next());
            assertFalse(rows.next());
            assertFalse(rows.next());
            assertFalse(rows.isClosed());
        }
    }

    @Test
    void positionAnswers(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            for (int type : new int[] {ResultSet.TYPE_FORWARD_ONLY,
                    ResultSet.TYPE_SCROLL_INSENSITIVE}) {
                try (Statement stmt = conn.createStatement(type, ResultSet.CONCUR_READ_ONLY)) {
                    assertPositions(stmt, "SELECT 17 WHERE false",
                            new Position(false, false, false, false, 0));
                    assertPositions(stmt, "SELECT 41",
                            new Position(true, false, false, false, 0),
                            new Position(false, true, true, false, 1));
                    assertPositions(stmt, THREE_ROWS,
                            new Position(true, false, false, false, 0),
                            new Position(false, true, false, false, 1),
                            new Position(false, false, false, false, 2),
                            new Position(false, false, true, false, 3));
                }
            }
        }
    }

    @Test
    void closeIsIdempotent(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            ResultSet rows = stmt.executeQuery(THREE_ROWS);
            try (rows) {
                assertFalse(rows.isClosed());
                rows.close();
                assertTrue(rows.isClosed());
                rows.close();
                assertTrue(rows.isClosed());
                assertResultClosed(rows::next);
                assertResultClosed(rows::getRow);
            }
        }
    }

    @Test
    void statementCloseClosesTheResultSet(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            Statement stmt = conn.createStatement();
            try (stmt; ResultSet rows = stmt.executeQuery(THREE_ROWS)) {
                assertTrue(rows.next());
                stmt.close();
                assertTrue(rows.isClosed());
                assertResultClosed(rows::next);
                assertFalse(conn.isClosed());
            }
        }
    }

    @Test
    void reExecutionClosesTheResultSet(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet first = stmt.executeQuery(THREE_ROWS)) {
            assertTrue(first.next());
            try (ResultSet second = stmt.executeQuery("SELECT 41")) {
                assertNotSame(first, second);
                assertTrue(first.isClosed());
                assertResultClosed(first::next);
                assertSame(stmt, second.getStatement());
                assertTrue(second.next());
                assertFalse(second.next());
            }
        }
    }

    @Test
    void getMoreResultsClosesIt(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            assertTrue(stmt.execute("SELECT 17; SELECT 23"));
            try (ResultSet first = stmt.getResultSet()) {
                assertTrue(first.next());
                assertTrue(stmt.getMoreResults());
                assertTrue(first.isClosed());
                assertResultClosed(first::next);
                try (ResultSet second = stmt.getResultSet()) {
                    assertNotSame(first, second);
                    assertTrue(second.next());
                    assertFalse(stmt.getMoreResults());
                    assertTrue(second.isClosed());
                }
            }
        }
    }

    @Test
    void reportsRequestedSettingsAndNoWarnings(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect();
                Statement stmt = conn.createStatement(ResultSet.TYPE_SCROLL_INSENSITIVE,
                        ResultSet.CONCUR_UPDATABLE);
                ResultSet rows = stmt.executeQuery(THREE_ROWS)) {
            assertSame(stmt, rows.getStatement());
            assertEquals(ResultSet.TYPE_SCROLL_INSENSITIVE, rows.getType());
            assertEquals(ResultSet.CONCUR_UPDATABLE, rows.getConcurrency());
            assertNull(rows.getCursorName());
            assertNull(rows.getWarnings());
            rows.clearWarnings();
            assertNull(rows.getWarnings());
        }
    }

    @Test
    void connectionCloseKeepsRows(TestDatabase db) throws SQLException {
        Connection conn = db.connect();
        try (conn; Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(THREE_ROWS)) {
            assertTrue(rows.next());
            assertEquals(1, rows.getRow());
            conn.close();
            assertTrue(conn.isClosed());
            assertFalse(rows.isClosed());
            assertTrue(rows.next());
            assertEquals(2, rows.getRow());
            assertTrue(rows.next());
            assertEquals(3, rows.getRow());
            assertFalse(rows.next());
            assertEquals(0, rows.getRow());
        }
    }

    @Test
    void closedResultWrappers(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            ResultSet rows = stmt.executeQuery(THREE_ROWS);
            try (rows) {
                assertTrue(rows.next());
                assertEquals(1, rows.getRow());
                assertSame(stmt, rows.getStatement());
                assertNotNull(rows.getMetaData());
                assertWrappers(rows);

                rows.close();
                rows.close();
                assertTrue(rows.isClosed());
                assertFalse(stmt.isClosed());
                assertFalse(conn.isClosed());
                assertWrappers(rows);
                assertTrue(rows.isClosed());

                assertResultClosed(rows::next);
                assertResultClosed(rows::getRow);
                assertResultClosed(rows::isBeforeFirst);
                assertResultClosed(rows::isAfterLast);
                assertResultClosed(rows::isFirst);
                assertResultClosed(rows::isLast);
                assertResultClosed(rows::getStatement);
                assertResultClosed(rows::getType);
                assertResultClosed(rows::getConcurrency);
                assertResultClosed(rows::getCursorName);
                assertResultClosed(rows::getWarnings);
                assertResultClosed(rows::clearWarnings);
                assertResultClosed(rows::getMetaData);
            }
        }
    }

    @Test
    void getMetaDataIsStable(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(THREE_ROWS)) {
            ResultSetMetaData metadata = rows.getMetaData();
            assertNotNull(metadata);
            assertSame(metadata, rows.getMetaData());
            assertTrue(rows.next());
            assertSame(metadata, rows.getMetaData());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void maxRowsCapsTraversalWithoutReplacingStagedData(TestDatabase db) throws SQLException {
        try (PgConnection conn = (PgConnection) db.connect();
                StmtCore stmt = (StmtCore) conn.createStatement()) {
            conn.lock.lock();
            try {
                // The staged statement already passes this limit; its public setter comes later.
                stmt.maxRows = 2;
                PgResultSet rows = (PgResultSet) stmt.executeQuery(THREE_ROWS);
                try (rows) {
                    ResultData data = stmt.results.get(0).rows;
                    assertSame(data, rows.data);
                    assertSame(rows, stmt.openResultSets.get(0));
                    assertEquals(3, data.rowCount());
                    assertPosition(rows, new Position(true, false, false, false, 0));
                    assertTrue(rows.next());
                    assertPosition(rows, new Position(false, true, false, false, 1));
                    assertEquals("17", data.string(0, 0));
                    assertTrue(rows.next());
                    assertPosition(rows, new Position(false, false, true, false, 2));
                    assertEquals("23", data.string(1, 0));
                    assertFalse(rows.next());
                    assertFalse(rows.next());
                    assertPosition(rows, new Position(false, false, false, true, 0));
                    assertSame(data, rows.data);
                    assertEquals("31", data.string(2, 0));
                    rows.close();
                    assertNull(rows.data);
                    assertTrue(stmt.openResultSets.isEmpty());
                }
            } finally {
                conn.lock.unlock();
            }
        }
    }

    private record Position(boolean before, boolean first, boolean last, boolean after, int row) {
    }

    private static void assertPositions(Statement stmt, String sql, Position before,
            Position... onRows) throws SQLException {
        try (ResultSet rows = stmt.executeQuery(sql)) {
            assertPosition(rows, before);
            for (Position onRow : onRows) {
                assertTrue(rows.next());
                assertPosition(rows, onRow);
            }
            Position after = onRows.length == 0
                    ? new Position(false, false, false, false, 0)
                    : new Position(false, false, false, true, 0);
            assertFalse(rows.next());
            assertPosition(rows, after);
            assertFalse(rows.next());
            assertPosition(rows, after);
        }
    }

    private static void assertPosition(ResultSet rows, Position expected) throws SQLException {
        assertEquals(expected, new Position(rows.isBeforeFirst(), rows.isFirst(), rows.isLast(),
                rows.isAfterLast(), rows.getRow()));
    }

    private static void assertWrappers(ResultSet rows) throws SQLException {
        assertTrue(rows.isWrapperFor(ResultSet.class));
        assertSame(rows, rows.unwrap(ResultSet.class));
        assertFalse(rows.isWrapperFor(String.class));
        assertSqlState(SQLException.class, null, () -> rows.unwrap(String.class));
    }

    private static void assertResultClosed(Executable call) {
        assertEquals("PSQLException", assertSqlState("55000", call).getClass().getSimpleName());
    }
}
