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
class StmtCompletionReplacementTest {
    @Test
    void successfulReplacementCompletesStatement(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            enableCompletion(statement);
            ResultSet prior = statement.executeQuery("SELECT 67");
            assertRow(prior, 67);
            assertFalse(prior.isClosed());

            assertPsqlState("55000", () -> statement.executeQuery("SELECT 71"));

            assertTrue(prior.isClosed());
            assertClosedOutcomes(statement);
        }
    }

    @Test
    void failedReplacementKeepsSqlError(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            enableCompletion(statement);
            ResultSet prior = statement.executeQuery("SELECT 67");
            assertRow(prior, 67);
            assertFalse(prior.isClosed());

            assertPsqlState("22012", () -> statement.executeQuery("SELECT 73 / 0"));

            assertTrue(prior.isClosed());
            assertClosedOutcomes(statement);
            try (Statement peer = connection.createStatement();
                    ResultSet rows = peer.executeQuery("SELECT 79")) {
                assertRow(rows, 79);
            }
        }
    }

    @Test
    void replacementClosesBothKeptResults(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            enableCompletion(statement);
            assertTrue(statement.execute("SELECT 41; SELECT 43"));
            ResultSet first = statement.getResultSet();
            assertTrue(statement.getMoreResults(Statement.KEEP_CURRENT_RESULT));
            ResultSet second = statement.getResultSet();
            assertRow(first, 41);
            assertRow(second, 43);
            assertFalse(first.isClosed());
            assertFalse(second.isClosed());

            assertPsqlState("55000", () -> statement.executeQuery("SELECT 47"));

            assertTrue(first.isClosed());
            assertTrue(second.isClosed());
            assertClosedOutcomes(statement);
        }
    }

    @Test
    void explicitCloseOfOnlyResultCompletesStatement(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            assertFalse(statement.isCloseOnCompletion());
            enableCompletion(statement);
            ResultSet rows = statement.executeQuery("SELECT 17");
            assertRow(rows, 17);
            assertFalse(statement.isClosed());
            rows.close();
            assertTrue(statement.isClosed());
        }
    }

    @Test
    void explicitCloseOfFinalKeptResultCompletesStatement(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            enableCompletion(statement);
            assertTrue(statement.execute("SELECT 19; SELECT 23"));
            ResultSet first = statement.getResultSet();
            assertRow(first, 19);
            assertTrue(statement.getMoreResults(Statement.KEEP_CURRENT_RESULT));
            ResultSet second = statement.getResultSet();
            first.close();
            assertTrue(first.isClosed());
            assertFalse(statement.isClosed());
            assertRow(second, 23);
            second.close();
            assertTrue(statement.isClosed());
        }
    }

    @Test
    void countDoesNotCompleteStatement(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            statement.executeUpdate("CREATE TEMP TABLE replacement_counts (v integer)");
            enableCompletion(statement);
            assertEquals(1, statement.executeUpdate("INSERT INTO replacement_counts VALUES (29)"));
            assertFalse(statement.isClosed());
            try (ResultSet rows = statement.executeQuery("SELECT v FROM replacement_counts")) {
                assertRow(rows, 29);
                assertFalse(statement.isClosed());
            }
            assertTrue(statement.isClosed());
        }
    }

    private static void enableCompletion(Statement statement) throws SQLException {
        statement.closeOnCompletion();
        assertTrue(statement.isCloseOnCompletion());
        assertFalse(statement.isClosed());
    }

    private static void assertRow(ResultSet rows, int expected) throws SQLException {
        assertTrue(rows.next());
        assertEquals(expected, rows.getInt(1));
        assertFalse(rows.next());
    }

    private static void assertClosedOutcomes(Statement statement) throws SQLException {
        assertTrue(statement.isClosed());
        assertPsqlState("55000", statement::getResultSet);
        assertPsqlState("55000", statement::getUpdateCount);
        assertPsqlState("55000", statement::getLargeUpdateCount);
    }

    private static void assertPsqlState(String sqlState, Executable call) {
        assertEquals("PSQLException", assertSqlState(sqlState, call).getClass().getSimpleName());
    }
}
