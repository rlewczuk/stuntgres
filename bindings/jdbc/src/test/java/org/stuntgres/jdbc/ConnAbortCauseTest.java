package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Savepoint;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class ConnAbortCauseTest {
    private static final String INSERT_KEY = "INSERT INTO abort_cause_key (id) VALUES (?)";

    @Test
    void failedTransactionCarriesFirstError(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement();
             PreparedStatement prepared = connection.prepareStatement("SELECT ?")) {
            prepared.setInt(1, 42);
            connection.setAutoCommit(false);
            SQLException original = failDivision(statement);
            SQLException direct = assertAborted(original, () -> statement.execute("SELECT 1"));
            SQLException parameterized = assertAborted(original, prepared::executeQuery);
            assertNotSame(direct, parameterized);
            assertNull(original.getCause());

            connection.rollback();
            try (ResultSet result = prepared.executeQuery()) {
                assertTrue(result.next());
                assertEquals(42, result.getInt(1));
                assertFalse(result.next());
            }
        }
    }

    @Test
    void rollbackClearsFirstError(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement()) {
            seedKey(connection);
            connection.setAutoCommit(false);
            assertRecovery(connection, statement, connection::rollback, connection::rollback);
        }
    }

    @Test
    void savepointRollbackClearsFirstError(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement()) {
            seedKey(connection);
            connection.setAutoCommit(false);
            Savepoint savepoint = connection.setSavepoint();
            Executable rollback = () -> connection.rollback(savepoint);
            assertRecovery(connection, statement, rollback, rollback);
        }
    }

    @Test
    void commitClearsFirstError(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement()) {
            seedKey(connection);
            connection.setAutoCommit(false);
            assertRecovery(connection, statement, connection::commit, connection::rollback);
            assertFalse(connection.getAutoCommit());
        }
    }

    @Test
    void sqlRollbackClearsFirstError(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement()) {
            seedKey(connection);
            connection.setAutoCommit(false);
            connection.setSavepoint("abort_cause_sp");
            assertRecovery(connection, statement, () -> statement.execute("ROLLBACK TO SAVEPOINT abort_cause_sp"),
                    connection::rollback);
        }
    }

    @Test
    void autoCommitDoesNotRetainCause(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement()) {
            assertTrue(connection.getAutoCommit());
            seedKey(connection);
            try (PreparedStatement duplicate = connection.prepareStatement(INSERT_KEY)) {
                duplicate.setInt(1, 1);
                failDivision(statement);
                assertEquals("42", queryString(connection, "SELECT 42"));
                failDuplicate(duplicate);
                assertEquals("42", queryString(connection, "SELECT 42"));
            }
        }
    }

    @Test
    void autoCommitDoesNotCarryCauseFromPriorTransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement()) {
            seedKey(connection);
            try (PreparedStatement duplicate = connection.prepareStatement(INSERT_KEY)) {
                duplicate.setInt(1, 1);
                connection.setAutoCommit(false);
                SQLException original = failDivision(statement);
                SQLException aborted = assertAborted(original, () -> statement.execute("SELECT 1"));

                connection.setAutoCommit(true);
                SQLException autoCommitFailure = failDuplicate(duplicate);
                connection.setAutoCommit(false);
                SQLException newFailure = failDuplicate(duplicate);
                assertNotSame(autoCommitFailure, newFailure);
                assertAborted(newFailure, () -> statement.execute("SELECT 1"));
                assertSame(original, aborted.getCause());
                connection.rollback();
                assertEquals("42", queryString(connection, "SELECT 42"));
            }
        }
    }

    private static void assertRecovery(Connection connection, Statement statement, Executable recover,
                                       Executable rollbackAgain) throws SQLException {
        try (PreparedStatement duplicate = connection.prepareStatement(INSERT_KEY)) {
            duplicate.setInt(1, 1);
            SQLException original = failDivision(statement);
            SQLException aborted = assertAborted(original, () -> statement.execute("SELECT 1"));

            assertDoesNotThrow(recover);
            // The next command must fail, so a successful query cannot do the clearing.
            SQLException newFailure = failDuplicate(duplicate);
            assertNotSame(original, newFailure);
            assertAborted(newFailure, () -> statement.execute("SELECT 1"));
            assertSame(original, aborted.getCause());
            assertNull(original.getCause());

            assertDoesNotThrow(rollbackAgain);
            assertEquals("42", queryString(connection, "SELECT 42"));
        }
    }

    private static void seedKey(Connection connection) throws SQLException {
        update(connection, "CREATE TEMP TABLE abort_cause_key (id int PRIMARY KEY)",
                "INSERT INTO abort_cause_key (id) VALUES (1)");
    }

    private static SQLException failDivision(Statement statement) {
        SQLException error = assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
        assertNull(error.getCause());
        return error;
    }

    private static SQLException failDuplicate(PreparedStatement duplicate) {
        SQLException error = assertSqlState("23505", duplicate::executeUpdate);
        assertNull(error.getCause());
        return error;
    }

    private static SQLException assertAborted(SQLException original, Executable action) {
        SQLException aborted = assertSqlState("25P02", action);
        assertSame(original, aborted.getCause());
        return aborted;
    }
}
