package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.BatchUpdateException;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** Statement batch behavior: counts, emptiness, clearing, failure shape and states. */
@DatabaseTest
@ReferenceToo
class StatementBatchTest {
    @Test
    void threeInserts(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            update(connection, "CREATE TEMP TABLE batch_three (id int PRIMARY KEY)");
            statement.addBatch("INSERT INTO batch_three VALUES (1)");
            statement.addBatch("INSERT INTO batch_three VALUES (2)");
            statement.addBatch("INSERT INTO batch_three VALUES (3)");
            assertArrayEquals(new int[] {1, 1, 1}, statement.executeBatch());
            statement.addBatch("INSERT INTO batch_three VALUES (4)");
            statement.addBatch("INSERT INTO batch_three VALUES (5)");
            statement.addBatch("INSERT INTO batch_three VALUES (6)");
            assertArrayEquals(new long[] {1L, 1L, 1L}, statement.executeLargeBatch());
            assertEquals(List.of(List.of("1"), List.of("2"), List.of("3"),
                    List.of("4"), List.of("5"), List.of("6")),
                    rows(connection, "SELECT id FROM batch_three ORDER BY id"));
        }
    }

    @Test
    void emptyBatch(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            assertArrayEquals(new int[0], statement.executeBatch());
            assertArrayEquals(new long[0], statement.executeLargeBatch());
        }
    }

    @Test
    void emptyBatchClosesTheCurrentResult(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            ResultSet previous = statement.executeQuery("SELECT 1");
            assertTrue(previous.next());
            assertArrayEquals(new int[0], statement.executeBatch());
            assertNull(statement.getResultSet());
            assertEquals(-1, statement.getUpdateCount());
            assertTrue(previous.isClosed());
            previous.close();
        }
    }

    @Test
    void batchIsClearedAfterExecution(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            update(connection, "CREATE TEMP TABLE batch_clear (id int PRIMARY KEY)");
            statement.addBatch("INSERT INTO batch_clear VALUES (1)");
            statement.addBatch("INSERT INTO batch_clear VALUES (2)");
            assertArrayEquals(new int[] {1, 1}, statement.executeBatch());
            assertArrayEquals(new int[0], statement.executeBatch());
            statement.addBatch("INSERT INTO batch_clear VALUES (3)");
            statement.clearBatch();
            assertArrayEquals(new int[0], statement.executeBatch());
            assertEquals(List.of(List.of("1"), List.of("2")),
                    rows(connection, "SELECT id FROM batch_clear ORDER BY id"));
        }
    }

    @Test
    void failureInAutoCommit(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Connection peer = db.connect();
                Statement statement = connection.createStatement()) {
            update(connection, "CREATE TABLE batch_auto (id int PRIMARY KEY)");
            statement.addBatch("INSERT INTO batch_auto VALUES (1)");
            statement.addBatch("INSERT INTO batch_auto VALUES (1)");
            statement.addBatch("INSERT INTO batch_auto VALUES (2)");
            BatchUpdateException failure = assertSqlState(BatchUpdateException.class, "23505",
                    () -> statement.executeBatch());
            assertArrayEquals(new int[] {-3, -3, -3}, failure.getUpdateCounts());
            assertEquals("23505", failure.getNextException().getSQLState());
            SQLException cause = assertInstanceOf(SQLException.class, failure.getCause());
            assertEquals("23505", cause.getSQLState());
            assertArrayEquals(new int[0], statement.executeBatch());
            assertEquals("0", queryString(peer, "SELECT count(*) FROM batch_auto"));
        }
    }

    @Test
    void failureAtEachPosition(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            update(connection, "CREATE TEMP TABLE batch_pos (id int PRIMARY KEY)");
            statement.executeUpdate("INSERT INTO batch_pos VALUES (1)");
            BatchUpdateException first = failingBatch(statement,
                    "INSERT INTO batch_pos VALUES (1)",
                    "INSERT INTO batch_pos VALUES (2)",
                    "INSERT INTO batch_pos VALUES (3)");
            assertArrayEquals(new int[] {-3, -3, -3}, first.getUpdateCounts());
            assertEquals(List.of(List.of("1")), rows(connection, "SELECT id FROM batch_pos"));
            BatchUpdateException middle = failingBatch(statement,
                    "INSERT INTO batch_pos VALUES (2)",
                    "INSERT INTO batch_pos VALUES (1)",
                    "INSERT INTO batch_pos VALUES (3)");
            assertArrayEquals(new int[] {-3, -3, -3}, middle.getUpdateCounts());
            assertEquals(List.of(List.of("1")), rows(connection, "SELECT id FROM batch_pos"));
            BatchUpdateException last = failingBatch(statement,
                    "INSERT INTO batch_pos VALUES (2)",
                    "INSERT INTO batch_pos VALUES (3)",
                    "INSERT INTO batch_pos VALUES (1)");
            assertArrayEquals(new int[] {-3, -3, -3}, last.getUpdateCounts());
            assertEquals(List.of(List.of("1")), rows(connection, "SELECT id FROM batch_pos"));
        }
    }

    @Test
    void failureInATransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            update(connection, "CREATE TEMP TABLE batch_txn (id int PRIMARY KEY)");
            connection.setAutoCommit(false);
            statement.addBatch("INSERT INTO batch_txn VALUES (1)");
            statement.addBatch("INSERT INTO batch_txn VALUES (1)");
            statement.addBatch("INSERT INTO batch_txn VALUES (2)");
            BatchUpdateException failure = assertSqlState(BatchUpdateException.class, "23505",
                    () -> statement.executeBatch());
            assertArrayEquals(new int[] {-3, -3, -3}, failure.getUpdateCounts());
            assertSqlState("25P02", () -> statement.execute("SELECT 1"));
            connection.rollback();
            assertEquals("0", queryString(connection, "SELECT count(*) FROM batch_txn"));
        }
    }

    @Test
    void largeCounts(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            update(connection, "CREATE TEMP TABLE batch_large (id int PRIMARY KEY)");
            statement.addBatch("INSERT INTO batch_large VALUES (1)");
            statement.addBatch("INSERT INTO batch_large VALUES (1)");
            statement.addBatch("INSERT INTO batch_large VALUES (2)");
            BatchUpdateException failure = assertSqlState(BatchUpdateException.class, "23505",
                    () -> statement.executeBatch());
            assertArrayEquals(new long[] {-3L, -3L, -3L}, failure.getLargeUpdateCounts());
            assertArrayEquals(new int[] {-3, -3, -3}, failure.getUpdateCounts());
        }
    }

    @Test
    void queryInABatch(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            statement.addBatch("SELECT 1");
            assertArrayEquals(new int[] {0}, statement.executeBatch());
            assertNull(statement.getResultSet());
            assertEquals(-1, statement.getUpdateCount());
        }
    }

    @Test
    void returningEntryAfterAKeysRequest(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            update(connection, "CREATE TEMP TABLE batch_returning (id int PRIMARY KEY)");
            statement.addBatch("INSERT INTO batch_returning VALUES (1) RETURNING id");
            int[] first = statement.executeBatch();
            statement.addBatch("INSERT INTO batch_returning VALUES (2) RETURNING id");
            statement.executeUpdate("INSERT INTO batch_returning VALUES (3)",
                    Statement.RETURN_GENERATED_KEYS);
            int[] second = statement.executeBatch();
            assertArrayEquals(first, second);
        }
    }

    @Test
    void multiStatementEntry(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            assertSqlState("0A000", () -> statement.addBatch(
                    "INSERT INTO batch_multi VALUES (1); INSERT INTO batch_multi VALUES (2)"));
            assertArrayEquals(new int[0], statement.executeBatch());
        }
    }

    @Test
    void mixedDmlAndDdl(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            statement.addBatch("CREATE TABLE batch_mixed (id int PRIMARY KEY, v int)");
            statement.addBatch("INSERT INTO batch_mixed VALUES (1, 0), (2, 0)");
            statement.addBatch("UPDATE batch_mixed SET v = 1 WHERE v = 0");
            assertArrayEquals(new int[] {0, 2, 2}, statement.executeBatch());
            assertEquals(List.of(List.of("1", "1"), List.of("2", "1")),
                    rows(connection, "SELECT id, v FROM batch_mixed ORDER BY id"));
        }
    }

    @Test
    void closedStatement(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            Statement statement = connection.createStatement();
            statement.close();
            assertSqlState("55000",
                    () -> statement.addBatch("INSERT INTO batch_closed VALUES (1)"));
            assertSqlState("55000", () -> statement.executeBatch());
            assertSqlState("55000", () -> statement.executeLargeBatch());
        }
    }

    /** Adds the entries, executes the batch and returns the 23505 failure it must raise. */
    private static BatchUpdateException failingBatch(Statement statement, String... entries)
            throws SQLException {
        for (String entry : entries) {
            statement.addBatch(entry);
        }
        return assertSqlState(BatchUpdateException.class, "23505",
                () -> statement.executeBatch());
    }
}