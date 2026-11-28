package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.BatchUpdateException;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.List;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** Prepared batch behavior: counts, parameters, clearing, failure shape and states. */
@DatabaseTest
@ReferenceToo
class PreparedBatchTest {
    @Test
    void threeEntries(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE pb_three (id int PRIMARY KEY)");
            try (PreparedStatement statement =
                    connection.prepareStatement("INSERT INTO pb_three VALUES (?)")) {
                for (int i = 1; i <= 3; i++) {
                    statement.setInt(1, i);
                    statement.addBatch();
                }
                assertArrayEquals(new int[] {1, 1, 1}, statement.executeBatch());
            }
            assertEquals(List.of(List.of("1"), List.of("2"), List.of("3")),
                    rows(connection, "SELECT id FROM pb_three ORDER BY id"));
        }
    }

    @Test
    void parametersStayAfterAddBatch(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE pb_params (v int)");
            try (PreparedStatement statement = connection.prepareStatement(
                    "INSERT INTO pb_params (v) VALUES (?)")) {
                statement.setInt(1, 42);
                statement.addBatch();
                assertArrayEquals(new int[] {1}, statement.executeBatch());
                assertFalse(statement.execute());
            }
            assertEquals(List.of(List.of("42"), List.of("42")),
                    rows(connection, "SELECT v FROM pb_params ORDER BY v"));
        }
    }

    @Test
    void missingParameter(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE pb_missing (v int)");
            try (PreparedStatement statement = connection.prepareStatement(
                    "INSERT INTO pb_missing (v) VALUES (?)")) {
                assertSqlState("22023", () -> {
                    statement.addBatch();
                    statement.executeBatch();
                });
            }
            assertEquals("0", queryString(connection, "SELECT count(*) FROM pb_missing"));
        }
    }

    @Test
    void failure(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE pb_fail (v int PRIMARY KEY)");
            try (PreparedStatement statement = connection.prepareStatement(
                    "INSERT INTO pb_fail (v) VALUES (?)")) {
                for (int value : new int[] {10, 11, 11, 12}) {
                    statement.setInt(1, value);
                    statement.addBatch();
                }
                BatchUpdateException failure = assertSqlState(BatchUpdateException.class, "23505",
                        () -> statement.executeBatch());
                assertArrayEquals(new int[] {-3, -3, -3, -3}, failure.getUpdateCounts());
                assertArrayEquals(new long[] {-3L, -3L, -3L, -3L},
                        failure.getLargeUpdateCounts());
                SQLException cause = assertInstanceOf(SQLException.class, failure.getCause());
                assertEquals("23505", cause.getSQLState());
                assertEquals("23505", failure.getNextException().getSQLState());
                assertArrayEquals(new int[0], statement.executeBatch());
            }
            assertEquals("0", queryString(connection, "SELECT count(*) FROM pb_fail"));
        }
    }

    @Test
    void failureInATransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE pb_txn (v int PRIMARY KEY)");
            connection.setAutoCommit(false);
            try (PreparedStatement statement =
                    connection.prepareStatement("INSERT INTO pb_txn (v) VALUES (?)")) {
                for (int value : new int[] {10, 11, 11, 12}) {
                    statement.setInt(1, value);
                    statement.addBatch();
                }
                BatchUpdateException failure = assertSqlState(BatchUpdateException.class, "23505",
                        () -> statement.executeBatch());
                assertArrayEquals(new int[] {-3, -3, -3, -3}, failure.getUpdateCounts());
                assertSqlState("25P02", () -> {
                    try (Statement probe = connection.createStatement()) {
                        probe.execute("SELECT 1");
                    }
                });
            }
            connection.rollback();
            assertEquals("0", queryString(connection, "SELECT count(*) FROM pb_txn"));
        }
    }

    @Test
    void clearBatch(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE pb_clear (v int)");
            try (PreparedStatement statement = connection.prepareStatement(
                    "INSERT INTO pb_clear (v) VALUES (?)")) {
                statement.setInt(1, 1);
                statement.addBatch();
                statement.setInt(1, 2);
                statement.addBatch();
                statement.clearBatch();
                assertArrayEquals(new int[0], statement.executeBatch());
                assertArrayEquals(new long[0], statement.executeLargeBatch());
            }
            assertEquals("0", queryString(connection, "SELECT count(*) FROM pb_clear"));
        }
    }

    @Test
    void addBatchWithText(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE pb_text (v int)");
            try (PreparedStatement statement =
                    connection.prepareStatement("INSERT INTO pb_text (v) VALUES (?)")) {
                assertSqlState("42809",
                        () -> statement.addBatch("INSERT INTO pb_text VALUES (1)"));
            }
        }
    }

    @Test
    void largeBatch(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE pb_large (id int PRIMARY KEY)");
            try (PreparedStatement statement =
                    connection.prepareStatement("INSERT INTO pb_large VALUES (?)")) {
                for (int i = 1; i <= 1000; i++) {
                    statement.setInt(1, i);
                    statement.addBatch();
                }
                int[] counts = statement.executeBatch();
                assertEquals(1000, counts.length);
                int sum = 0;
                for (int count : counts) {
                    assertEquals(1, count);
                    sum += count;
                }
                assertEquals(1000, sum);
            }
            assertEquals("1000", queryString(connection, "SELECT count(*) FROM pb_large"));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void noRewrite(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("reWriteBatchedInserts", "true");
        try (Connection connection = db.connect(properties)) {
            update(connection, "CREATE TEMP TABLE pb_rewrite (id int PRIMARY KEY)");
            try (PreparedStatement statement =
                    connection.prepareStatement("INSERT INTO pb_rewrite VALUES (?)")) {
                for (int i = 1; i <= 3; i++) {
                    statement.setInt(1, i);
                    statement.addBatch();
                }
                assertArrayEquals(new int[] {1, 1, 1}, statement.executeBatch());
            }
            assertEquals(List.of(List.of("1"), List.of("2"), List.of("3")),
                    rows(connection, "SELECT id FROM pb_rewrite ORDER BY id"));
        }
    }

    // Design 8.2 checks a missing parameter at addBatch; pgjdbc checks at executeBatch.
    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void missingParameterAtAddBatch(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE pb_add_missing (v int)");
            try (PreparedStatement statement = connection.prepareStatement(
                    "INSERT INTO pb_add_missing (v) VALUES (?)")) {
                assertSqlState("22023", statement::addBatch);
                assertArrayEquals(new int[0], statement.executeBatch());
            }
            assertEquals("0", queryString(connection, "SELECT count(*) FROM pb_add_missing"));
        }
    }

    // Design 8.1 refuses a multi-statement batch entry; pgjdbc accepts the text.
    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void multiStatementText(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE pb_multi_a (v int)");
            update(connection, "CREATE TEMP TABLE pb_multi_b (v int)");
            try (PreparedStatement statement = connection.prepareStatement(
                    "INSERT INTO pb_multi_a (v) VALUES (?); "
                            + "INSERT INTO pb_multi_b (v) VALUES (?)")) {
                statement.setInt(1, 10);
                statement.setInt(2, 20);
                assertSqlState("0A000", statement::addBatch);
                assertArrayEquals(new int[0], statement.executeBatch());
            }
            assertEquals("0", queryString(connection, "SELECT count(*) FROM pb_multi_a"));
            assertEquals("0", queryString(connection, "SELECT count(*) FROM pb_multi_b"));
        }
    }
}