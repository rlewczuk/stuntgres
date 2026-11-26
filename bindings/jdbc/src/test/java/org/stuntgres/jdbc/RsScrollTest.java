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
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class RsScrollTest {
    private static final String FIVE_ROWS =
            "SELECT n FROM (VALUES (43), (11), (37), (23), (31)) AS input(n) ORDER BY n";

    @Test
    void forwardOnlyRefuses(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement();
                ResultSet rows = stmt.executeQuery(FIVE_ROWS)) {
            assertTrue(rows.next());
            for (Executable operation : navigation(rows)) {
                assertFailure("24000", operation);
                assertEquals(1, rows.getRow());
            }
            assertTrue(rows.next());
            assertEquals(2, rows.getRow());
        }
    }

    @Test
    void scrollInsensitiveWalk(TestDatabase db) throws SQLException {
        scrollWalk(db, ResultSet.TYPE_SCROLL_INSENSITIVE);
    }

    @Test
    void scrollSensitiveBehavesLikeInsensitive(TestDatabase db) throws SQLException {
        scrollWalk(db, ResultSet.TYPE_SCROLL_SENSITIVE);
    }

    @Test
    void absolute(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = scrollable(connection);
                ResultSet rows = stmt.executeQuery(FIVE_ROWS)) {
            assertTrue(rows.absolute(3));
            assertEquals(3, rows.getRow());
            assertTrue(rows.absolute(-1));
            assertEquals(5, rows.getRow());
            assertFalse(rows.absolute(0));
            assertBeforeFirst(rows);
            assertFalse(rows.absolute(6));
            assertAfterLast(rows);
            assertFalse(rows.absolute(-6));
            assertBeforeFirst(rows);
            assertTrue(rows.next());
            assertEquals(1, rows.getRow());
        }
    }

    @Test
    void relative(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = scrollable(connection);
                ResultSet rows = stmt.executeQuery(FIVE_ROWS)) {
            assertTrue(rows.absolute(3));
            assertTrue(rows.relative(1));
            assertEquals(4, rows.getRow());
            assertTrue(rows.relative(0));
            assertEquals(4, rows.getRow());
            assertTrue(rows.relative(-3));
            assertEquals(1, rows.getRow());
            assertFalse(rows.relative(-1));
            assertBeforeFirst(rows);
            assertFalse(rows.relative(0));
            assertBeforeFirst(rows);
            assertTrue(rows.relative(1));
            assertEquals(1, rows.getRow());
            assertFalse(rows.relative(5));
            assertAfterLast(rows);
            assertTrue(rows.relative(-1));
            assertEquals(5, rows.getRow());
        }
    }

    @Test
    void emptyResult(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = scrollable(connection);
                ResultSet rows = stmt.executeQuery("SELECT 11 WHERE FALSE")) {
            assertFalse(rows.first());
            assertFalse(rows.last());
            assertFalse(rows.absolute(1));
            assertFalse(rows.previous());
            assertFalse(rows.relative(0));
            rows.afterLast();
            assertFalse(rows.next());
            rows.beforeFirst();
            assertFalse(rows.isBeforeFirst());
            assertFalse(rows.isAfterLast());
            assertFalse(rows.isFirst());
            assertFalse(rows.isLast());
            assertEquals(0, rows.getRow());
        }
    }

    @Test
    void oneRow(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = scrollable(connection);
                ResultSet rows = stmt.executeQuery("SELECT 11")) {
            assertTrue(rows.first());
            assertTrue(rows.isFirst());
            assertTrue(rows.isLast());
            assertEquals(1, rows.getRow());
            assertTrue(rows.last());
            assertTrue(rows.isFirst());
            assertTrue(rows.isLast());
            assertEquals(1, rows.getRow());
            assertFalse(rows.previous());
            assertBeforeFirst(rows);
        }
    }

    @Test
    void fetchDirection(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement forward = connection.createStatement();
                Statement scroll = scrollable(connection);
                ResultSet forwardRows = forward.executeQuery(FIVE_ROWS);
                ResultSet scrollRows = scroll.executeQuery(FIVE_ROWS)) {
            forwardRows.setFetchDirection(ResultSet.FETCH_FORWARD);
            assertFailure("24000", () -> forwardRows.setFetchDirection(ResultSet.FETCH_REVERSE));
            assertFailure("24000", () -> forwardRows.setFetchDirection(ResultSet.FETCH_UNKNOWN));
            assertEquals(ResultSet.FETCH_FORWARD, forwardRows.getFetchDirection());
            scrollRows.setFetchDirection(ResultSet.FETCH_REVERSE);
            assertEquals(ResultSet.FETCH_REVERSE, scrollRows.getFetchDirection());
            assertFailure("22023", () -> scrollRows.setFetchDirection(9999));
            assertEquals(ResultSet.FETCH_REVERSE, scrollRows.getFetchDirection());
            scrollRows.setFetchDirection(ResultSet.FETCH_UNKNOWN);
            assertEquals(ResultSet.FETCH_UNKNOWN, scrollRows.getFetchDirection());
            assertTrue(scrollRows.next());
            assertEquals(1, scrollRows.getRow());
        }
    }

    @Test
    void fetchSize(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = scrollable(connection);
                ResultSet rows = stmt.executeQuery(FIVE_ROWS)) {
            rows.setFetchSize(2);
            assertEquals(2, rows.getFetchSize());
            assertFailure("22023", () -> rows.setFetchSize(-1));
            assertEquals(2, rows.getFetchSize());
            assertTrue(rows.last());
            assertEquals(5, rows.getRow());
            rows.setFetchSize(0);
            assertEquals(0, rows.getFetchSize());
        }
    }

    @Test
    void closedResultRefuses(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            for (int type : new int[] {ResultSet.TYPE_FORWARD_ONLY,
                    ResultSet.TYPE_SCROLL_INSENSITIVE}) {
                try (Statement stmt = connection.createStatement(type,
                        ResultSet.CONCUR_READ_ONLY)) {
                    ResultSet rows = stmt.executeQuery(FIVE_ROWS);
                    try (rows) {
                        assertTrue(rows.next());
                    }
                    assertTrue(rows.isClosed());
                    for (Executable operation : navigation(rows)) {
                        assertFailure("55000", operation);
                    }
                    assertFailure("55000", () -> rows.setFetchDirection(9999));
                    assertFailure("55000", rows::getFetchDirection);
                    assertFailure("55000", () -> rows.setFetchSize(-1));
                    assertFailure("55000", rows::getFetchSize);
                }
            }
        }
    }

    private static void scrollWalk(TestDatabase db, int type) throws SQLException {
        try (Connection connection = db.connect();
                Statement stmt = connection.createStatement(type, ResultSet.CONCUR_READ_ONLY);
                ResultSet rows = stmt.executeQuery(FIVE_ROWS)) {
            assertEquals(type, rows.getType());
            assertTrue(rows.last());
            assertEquals(5, rows.getRow());
            assertTrue(rows.isLast());
            assertTrue(rows.previous());
            assertEquals(4, rows.getRow());
            assertTrue(rows.first());
            assertEquals(1, rows.getRow());
            assertTrue(rows.isFirst());
            rows.afterLast();
            assertAfterLast(rows);
            assertTrue(rows.previous());
            assertEquals(5, rows.getRow());
            rows.beforeFirst();
            assertBeforeFirst(rows);
        }
    }

    private static Statement scrollable(Connection connection) throws SQLException {
        return connection.createStatement(ResultSet.TYPE_SCROLL_INSENSITIVE,
                ResultSet.CONCUR_READ_ONLY);
    }

    private static Executable[] navigation(ResultSet rows) {
        return new Executable[] {rows::previous, rows::first, rows::last, rows::beforeFirst,
            rows::afterLast, () -> rows.absolute(1), () -> rows.relative(1)};
    }

    private static void assertBeforeFirst(ResultSet rows) throws SQLException {
        assertTrue(rows.isBeforeFirst());
        assertFalse(rows.isAfterLast());
        assertEquals(0, rows.getRow());
    }

    private static void assertAfterLast(ResultSet rows) throws SQLException {
        assertTrue(rows.isAfterLast());
        assertFalse(rows.isBeforeFirst());
        assertEquals(0, rows.getRow());
    }

    private static void assertFailure(String state, Executable operation) {
        assertEquals("PSQLException", assertSqlState(state, operation).getClass().getSimpleName());
    }
}
