package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.PreparedStatement;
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
class StmtExecuteTest {
    @Test
    void executeQueryReturnsAResultSet(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            try (ResultSet rows = statement.executeQuery("SELECT 1")) {
                assertNotNull(rows);
            }
            statement.execute("CREATE TABLE stmt_query_returning(a int)");
            try (ResultSet rows = statement.executeQuery(
                    "INSERT INTO stmt_query_returning VALUES (1) RETURNING a")) {
                assertNotNull(rows);
            }
        }
    }

    @Test
    void executeQueryWithoutRows(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            String ddl = "CREATE TABLE q1(a int)";
            assertPsqlState("02000", () -> statement.executeQuery(ddl));
            assertPsqlState("42P07", () -> statement.execute(ddl));
        }
    }

    @Test
    void executeQueryWithTwoResults(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertPsqlState("0100E", () -> statement.executeQuery("SELECT 1; SELECT 2"));
        }
    }

    @Test
    void executeQueryClassifiesFirstResultBeforeMultiplicity(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertPsqlState("02000", () -> statement.executeQuery(
                    "CREATE TEMP TABLE q_first_count(a int); SELECT 1"));
            assertPsqlState("42P07", () -> statement.execute(
                    "CREATE TEMP TABLE q_first_count(a int)"));
            assertPsqlState("0100E", () -> statement.executeQuery(
                    "SELECT 1; CREATE TEMP TABLE q_first_rows(a int)"));
        }
    }

    @Test
    void updateCounts(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertEquals(0, statement.executeUpdate("CREATE TABLE stmt_int_counts(a int)"));
            assertEquals(3, statement.executeUpdate(
                    "INSERT INTO stmt_int_counts VALUES (1), (2), (3)"));
            assertEquals(2, statement.executeUpdate(
                    "UPDATE stmt_int_counts SET a = a + 10 WHERE a < 3"));
            assertEquals(1, statement.executeUpdate("DELETE FROM stmt_int_counts WHERE a = 3"));
            assertEquals(0, statement.executeUpdate(""));
            assertEquals(4, statement.executeUpdate("SELECT a INTO TEMP TABLE stmt_int_selected "
                    + "FROM (VALUES (1), (2), (3), (4)) AS v(a)"));
        }
    }

    @Test
    void concurrentIndexExecutesInAutocommit(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertTrue(connection.getAutoCommit());
            statement.execute("CREATE TABLE stmt_concurrent_index(k int)");
            statement.execute("INSERT INTO stmt_concurrent_index VALUES (1)");
            try (PreparedStatement index = connection.prepareStatement(
                    "CREATE INDEX CONCURRENTLY stmt_concurrent_index_idx ON stmt_concurrent_index(k)")) {
                assertFalse(index.execute());
                assertNull(index.getResultSet());
                assertEquals(0, index.getUpdateCount());
            }
            assertTrue(connection.getAutoCommit());
            try (ResultSet rows = statement.executeQuery(
                    "SELECT k, indisvalid FROM stmt_concurrent_index CROSS JOIN pg_catalog.pg_index "
                    + "WHERE indexrelid = 'stmt_concurrent_index_idx'::regclass "
                    + "AND indrelid = 'stmt_concurrent_index'::regclass")) {
                assertTrue(rows.next());
                assertEquals(1, rows.getInt(1));
                assertTrue(rows.getBoolean(2));
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void executeUpdateWithRows(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            statement.execute("CREATE TABLE stmt_update_rows(a int)");
            assertPsqlState("0100E", () -> statement.executeUpdate("SELECT 1"));
            assertPsqlState("0100E", () -> statement.executeUpdate(
                    "INSERT INTO stmt_update_rows VALUES (1); SELECT 1"));
        }
    }

    @Test
    void largeUpdate(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertEquals(0L, statement.executeLargeUpdate("CREATE TABLE stmt_long_counts(a int)"));
            assertEquals(3L, statement.executeLargeUpdate(
                    "INSERT INTO stmt_long_counts VALUES (1), (2), (3)"));
            assertEquals(2L, statement.executeLargeUpdate(
                    "UPDATE stmt_long_counts SET a = a + 10 WHERE a < 3"));
            assertEquals(1L, statement.executeLargeUpdate(
                    "DELETE FROM stmt_long_counts WHERE a = 3"));
            assertEquals(0L, statement.executeLargeUpdate(""));
            assertEquals(4L, statement.executeLargeUpdate(
                    "SELECT a INTO TEMP TABLE stmt_long_selected "
                    + "FROM (VALUES (1), (2), (3), (4)) AS v(a)"));
        }
    }

    @Test
    void merge(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            statement.execute("CREATE TABLE stmt_merge_counts(id int, a int)");
            statement.execute("INSERT INTO stmt_merge_counts VALUES (1, 10)");
            assertEquals(2, statement.executeUpdate("""
                    MERGE INTO stmt_merge_counts AS target
                    USING (VALUES (1, 11), (2, 20)) AS source(id, a)
                    ON target.id = source.id
                    WHEN MATCHED THEN UPDATE SET a = source.a
                    WHEN NOT MATCHED THEN INSERT (id, a) VALUES (source.id, source.a)
                    """));
        }
    }

    @Test
    void closedStatement(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            Statement statement = connection.createStatement();
            try (statement) {
                statement.close();
                String ddl = "CREATE TEMP TABLE stmt_closed(a int)";
                assertPsqlState("55000", () -> statement.executeQuery("SELECT 1"));
                assertPsqlState("55000", () -> statement.executeUpdate(ddl));
                assertPsqlState("55000", () -> statement.executeLargeUpdate(ddl));
            }
        }
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}
