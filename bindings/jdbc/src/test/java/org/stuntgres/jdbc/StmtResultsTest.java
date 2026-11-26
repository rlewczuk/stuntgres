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
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@ReferenceToo
class StmtResultsTest {
    @Test
    void recordedSequence(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.execute("CREATE TABLE r (v int)");
            assertTrue(stmt.execute("SELECT 1; /* only a comment */; INSERT INTO r VALUES (7);"
                    + " ; SELECT 2"));
            ResultSet first = assertRows(stmt);
            assertFalse(stmt.getMoreResults());
            assertNoRows(stmt, 0);
            assertFalse(stmt.getMoreResults());
            assertNoRows(stmt, 1);
            assertTrue(stmt.getMoreResults());
            assertNotSame(first, assertRows(stmt));
            assertFalse(stmt.getMoreResults());
            assertNoRows(stmt, -1);
        }
    }

    @Test
    void singleQuery(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            assertTrue(stmt.execute("SELECT 12"));
            assertRows(stmt);
            assertFalse(stmt.getMoreResults());
            assertNoRows(stmt, -1);
            assertFalse(stmt.getMoreResults());
            assertNoRows(stmt, -1);
        }
    }

    @Test
    void singleUpdate(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.execute("CREATE TABLE single_update (v int)");
            assertFalse(stmt.execute("INSERT INTO single_update VALUES (5), (6)"));
            assertNoRows(stmt, 2);
        }
    }

    @Test
    void getResultSetIsStable(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            assertTrue(stmt.execute("SELECT 17"));
            assertSame(assertRows(stmt), stmt.getResultSet());
        }
    }

    @Test
    void keepAndCloseModes(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.execute("CREATE TABLE result_modes (v int)");
            assertTrue(stmt.execute("SELECT 11; SELECT 23;"
                    + " INSERT INTO result_modes VALUES (41), (42); SELECT 37;"
                    + " INSERT INTO result_modes VALUES (43)"));
            ResultSet first = assertRows(stmt);

            assertTrue(stmt.getMoreResults(Statement.KEEP_CURRENT_RESULT));
            ResultSet second = assertRows(stmt);
            assertNotSame(first, second);
            assertSame(second, stmt.getResultSet());

            assertFalse(stmt.getMoreResults(Statement.CLOSE_CURRENT_RESULT));
            assertNoRows(stmt, 2);

            assertTrue(stmt.getMoreResults(Statement.CLOSE_ALL_RESULTS));
            ResultSet third = assertRows(stmt);
            assertNotSame(first, third);
            assertNotSame(second, third);

            assertFalse(stmt.getMoreResults());
            assertNoRows(stmt, 1);
            assertFalse(stmt.getMoreResults());
            assertNoRows(stmt, -1);
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void invalidMode(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.execute("CREATE TABLE rejected_mode (v int)");
            assertTrue(stmt.execute("SELECT 31; INSERT INTO rejected_mode VALUES (8), (9);"
                    + " SELECT 47"));
            ResultSet current = assertRows(stmt);

            assertSqlState(PSQLException.class, "22023", () -> stmt.getMoreResults(99));
            assertSame(current, assertRows(stmt));
            assertFalse(stmt.getMoreResults(Statement.KEEP_CURRENT_RESULT));
            assertNoRows(stmt, 2);

            assertSqlState(PSQLException.class, "22023", () -> stmt.getMoreResults(99));
            assertNoRows(stmt, 2);
            assertTrue(stmt.getMoreResults(Statement.CLOSE_ALL_RESULTS));
            assertNotSame(current, assertRows(stmt));
            assertFalse(stmt.getMoreResults());
            assertNoRows(stmt, -1);
        }
    }

    @Test
    void beforeAnyExecution(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            assertNoRows(stmt, -1);
        }
    }

    @Test
    void reExecutionReplacesResults(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            assertTrue(stmt.execute("SELECT 51; SELECT 52"));
            ResultSet first = assertRows(stmt);
            assertTrue(stmt.execute("SELECT 61"));
            assertNotSame(first, assertRows(stmt));
            assertFalse(stmt.getMoreResults());
            assertNoRows(stmt, -1);
        }
    }

    @Test
    void errorLeavesNoResults(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            assertTrue(stmt.execute("SELECT 73"));
            assertRows(stmt);
            assertPsqlState("22012", () -> stmt.execute("SELECT 74; SELECT 1 / 0; SELECT 75"));
            assertNoRows(stmt, -1);
        }
    }

    @Test
    void closedStatement(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            Statement stmt = connection.createStatement();
            stmt.close();
            assertPsqlState("55000", stmt::getResultSet);
            assertPsqlState("55000", stmt::getUpdateCount);
            assertPsqlState("55000", stmt::getLargeUpdateCount);
            assertPsqlState("55000", stmt::getMoreResults);
            assertPsqlState("55000", () -> stmt.getMoreResults(Statement.KEEP_CURRENT_RESULT));
        }
    }

    private static ResultSet assertRows(Statement stmt) throws SQLException {
        ResultSet rows = stmt.getResultSet();
        assertNotNull(rows);
        assertEquals(-1, stmt.getUpdateCount());
        assertEquals(-1L, stmt.getLargeUpdateCount());
        return rows;
    }

    private static void assertNoRows(Statement stmt, int count) throws SQLException {
        assertNull(stmt.getResultSet());
        assertEquals(count, stmt.getUpdateCount());
        assertEquals((long) count, stmt.getLargeUpdateCount());
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}
