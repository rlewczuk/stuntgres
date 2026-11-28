package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class ConnTxnTest {
    private static final String RESTORED_SETTING_AND_LITERAL =
            "SELECT current_setting('standard_conforming_strings'), 'a\\'";

    @Test
    void autoCommitByDefault(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(); Connection peer = db.connect()) {
            assertTrue(writer.getAutoCommit());
            update(writer, "CREATE TABLE txn_default (id int PRIMARY KEY)",
                    "INSERT INTO txn_default VALUES (1)");
            assertEquals(List.of(List.of("1")), rows(peer, "SELECT id FROM txn_default"));
        }
    }

    @Test
    void uncommittedIsInvisible(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(); Connection peer = db.connect()) {
            update(writer, "CREATE TABLE txn_visibility (id int PRIMARY KEY)");
            writer.setAutoCommit(false);
            assertFalse(writer.getAutoCommit());
            update(writer, "INSERT INTO txn_visibility VALUES (2)");
            writer.setAutoCommit(false);
            assertEquals(List.of(List.of("2")), rows(writer, "SELECT id FROM txn_visibility"));
            assertEquals(List.of(), rows(peer, "SELECT id FROM txn_visibility"));
            writer.commit();
            assertFalse(writer.getAutoCommit());
            assertEquals(List.of(List.of("2")), rows(peer, "SELECT id FROM txn_visibility"));
        }
    }

    @Test
    void rollbackDiscards(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(); Connection peer = db.connect()) {
            update(writer, "CREATE TABLE txn_rollback (id int PRIMARY KEY)");
            writer.setAutoCommit(false);
            update(writer, "INSERT INTO txn_rollback VALUES (3)");
            writer.rollback();
            assertEquals(List.of(), rows(peer, "SELECT id FROM txn_rollback"));
            assertEquals(List.of(), rows(writer, "SELECT id FROM txn_rollback"));
            assertFalse(writer.getAutoCommit());
        }
    }

    @Test
    void commitInAutoCommit(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertPsqlState("25P01", connection::commit);
        }
    }

    @Test
    void rollbackInAutoCommit(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertPsqlState("25P01", connection::rollback);
        }
    }

    @Test
    void setAutoCommitTrueCommits(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(); Connection peer = db.connect()) {
            update(writer, "CREATE TABLE txn_switch (id int PRIMARY KEY)");
            writer.setAutoCommit(false);
            update(writer, "INSERT INTO txn_switch VALUES (4)");
            assertEquals(List.of(), rows(peer, "SELECT id FROM txn_switch"));
            writer.setAutoCommit(true);
            assertTrue(writer.getAutoCommit());
            assertEquals(List.of(List.of("4")), rows(peer, "SELECT id FROM txn_switch"));
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement()) {
            connection.setAutoCommit(false);
            assertPsqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertPsqlState("25P02", () -> statement.execute("SELECT 1"));
            connection.rollback();
            assertEquals("42", queryString(connection, "SELECT 42"));
        }
    }

    @Test
    void commitAfterFailure(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(); Connection peer = db.connect();
             Statement statement = writer.createStatement()) {
            update(peer, "CREATE TABLE txn_failed_commit (id int PRIMARY KEY)");
            writer.setAutoCommit(false);
            update(writer, "INSERT INTO txn_failed_commit VALUES (7)");
            assertPsqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertPsqlState("25P02", () -> statement.execute("SELECT 1"));
            assertNull(writer.getWarnings());
            writer.commit();
            assertNull(writer.getWarnings());
            assertFalse(writer.getAutoCommit());
            assertEquals(List.of(), rows(peer, "SELECT id FROM txn_failed_commit"));
            assertEquals("42", queryString(writer, "SELECT 42"));
            update(writer, "INSERT INTO txn_failed_commit VALUES (8)");
            assertEquals(List.of(), rows(peer, "SELECT id FROM txn_failed_commit"));
            writer.commit();
            assertEquals(List.of(List.of("8")), rows(peer, "SELECT id FROM txn_failed_commit"));
        }
    }

    @Test
    void userSentTransactionControl(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(); Connection peer = db.connect()) {
            update(writer, "CREATE TABLE txn_sql (id int PRIMARY KEY)", "BEGIN",
                    "INSERT INTO txn_sql VALUES (5)");
            assertEquals(List.of(), rows(peer, "SELECT id FROM txn_sql"));
            update(writer, "ROLLBACK");
            assertEquals(List.of(), rows(writer, "SELECT id FROM txn_sql"));
            assertTrue(writer.getAutoCommit());

            writer.setAutoCommit(false);
            update(writer, "INSERT INTO txn_sql VALUES (6)", "COMMIT");
            assertFalse(writer.getAutoCommit());
            assertEquals(List.of(List.of("6")), rows(peer, "SELECT id FROM txn_sql"));
        }
    }

    @Test
    void atomicMultiStatement(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(); Connection peer = db.connect();
             Statement statement = writer.createStatement()) {
            update(writer, "CREATE TABLE txn_atomic (id int PRIMARY KEY)");
            assertPsqlState("23505", () -> statement.execute(
                    "INSERT INTO txn_atomic VALUES (1); INSERT INTO txn_atomic VALUES (1); "
                            + "INSERT INTO txn_atomic VALUES (2)"));
            assertEquals(List.of(), rows(peer, "SELECT id FROM txn_atomic"));
            assertEquals("42", queryString(writer, "SELECT 42"));
        }
    }

    @Test
    void commitInsideAString(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(); Connection peer = db.connect();
             Statement statement = writer.createStatement()) {
            update(writer, "CREATE TABLE txn_commit_string (id int PRIMARY KEY)");
            assertPsqlState("23505", () -> statement.execute("INSERT INTO txn_commit_string "
                    + "VALUES (8); COMMIT; INSERT INTO txn_commit_string VALUES (8)"));
            assertEquals(List.of(List.of("8")), rows(peer, "SELECT id FROM txn_commit_string"));
            assertEquals("42", queryString(writer, "SELECT 42"));
        }
    }

    @Test
    void closeRollsBack(TestDatabase db) throws SQLException {
        try (Connection peer = db.connect()) {
            try (Connection writer = db.connect()) {
                update(writer, "CREATE TABLE txn_close (id int PRIMARY KEY)");
                writer.setAutoCommit(false);
                update(writer, "INSERT INTO txn_close VALUES (9)");
                assertEquals(List.of(), rows(peer, "SELECT id FROM txn_close"));
            }
            assertEquals(List.of(), rows(peer, "SELECT id FROM txn_close"));
        }
    }

    @Test
    void resultSetSurvivesCommit(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement()) {
            connection.setAutoCommit(false);
            try (ResultSet result = statement.executeQuery("VALUES ('first'), ('second') ORDER BY 1")) {
                assertTrue(result.next());
                assertEquals("first", result.getString(1));
                connection.commit();
                assertTrue(result.next());
                assertEquals("second", result.getString(1));
                assertFalse(result.next());
            }
        }
    }

    @Test
    @Timeout(15)
    void cancelInTransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement()) {
            connection.setAutoCommit(false);
            assertEquals("1", queryString(connection, "SELECT 1"));
            statement.setQueryTimeout(1);
            assertPsqlState("57014", () -> statement.execute("SELECT pg_sleep(5)"));
            statement.setQueryTimeout(0);
            assertPsqlState("25P02", () -> statement.execute("SELECT 1"));
            connection.rollback();
            assertEquals("42", queryString(connection, "SELECT 42"));
        }
    }

    @Test
    void closedConnection(TestDatabase db) throws SQLException {
        Connection connection = db.connect();
        connection.close();
        assertPsqlState("08003", connection::commit);
    }

    @Test
    void sessionRefreshAtTransactionEnd(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertEquals("on", queryString(connection, "SHOW standard_conforming_strings"));

            localSettingOff(connection);
            connection.commit();
            assertFalse(connection.getAutoCommit());
            assertRestoredDirect(connection);

            localSettingOff(connection);
            connection.commit();
            assertFalse(connection.getAutoCommit());
            assertRestoredPrepared(connection);

            localSettingOff(connection);
            connection.rollback();
            assertFalse(connection.getAutoCommit());
            assertRestoredDirect(connection);

            localSettingOff(connection);
            connection.rollback();
            assertFalse(connection.getAutoCommit());
            assertRestoredPrepared(connection);

            localSettingOff(connection);
            connection.setAutoCommit(true);
            assertTrue(connection.getAutoCommit());
            assertRestoredDirect(connection);

            localSettingOff(connection);
            connection.setAutoCommit(true);
            assertTrue(connection.getAutoCommit());
            assertRestoredPrepared(connection);

            localSettingOff(connection);
            assertPsqlState("22012", () -> queryString(connection, "SELECT 1/0"));
            assertNull(connection.getWarnings());
            connection.commit();
            assertNull(connection.getWarnings());
            assertFalse(connection.getAutoCommit());
            assertRestoredDirect(connection);

            localSettingOff(connection);
            assertPsqlState("22012", () -> queryString(connection, "SELECT 1/0"));
            assertNull(connection.getWarnings());
            connection.commit();
            assertNull(connection.getWarnings());
            assertFalse(connection.getAutoCommit());
            assertRestoredPrepared(connection);
        }
    }

    private static void localSettingOff(Connection connection) throws SQLException {
        connection.setAutoCommit(false);
        update(connection, "SET LOCAL standard_conforming_strings = off");
        assertEquals("off", queryString(connection, "SHOW standard_conforming_strings"));
    }

    private static void assertRestoredDirect(Connection connection) throws SQLException {
        assertEquals(List.of(List.of("on", "a\\")),
                rows(connection, RESTORED_SETTING_AND_LITERAL));
    }

    private static void assertRestoredPrepared(Connection connection) throws SQLException {
        try (PreparedStatement statement =
                connection.prepareStatement(RESTORED_SETTING_AND_LITERAL);
                ResultSet result = statement.executeQuery()) {
            assertTrue(result.next());
            assertEquals("on", result.getString(1));
            assertEquals("a\\", result.getString(2));
            assertFalse(result.next());
        }
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}
