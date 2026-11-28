package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.SQLException;
import java.util.List;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class ConnTxnOptionsTest {
    private static final int[] LEVELS = {
        Connection.TRANSACTION_READ_UNCOMMITTED, Connection.TRANSACTION_READ_COMMITTED,
        Connection.TRANSACTION_REPEATABLE_READ, Connection.TRANSACTION_SERIALIZABLE,
    };
    private static final String[] LEVEL_NAMES = {
        "read uncommitted", "read committed", "repeatable read", "serializable",
    };

    @Test
    void defaultIsolation(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertEquals(Connection.TRANSACTION_READ_COMMITTED,
                    connection.getTransactionIsolation());
        }
    }

    @Test
    void eachLevel(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            for (int i = 0; i < LEVELS.length; i++) {
                connection.setTransactionIsolation(LEVELS[i]);
                assertEquals(LEVELS[i], connection.getTransactionIsolation());
                // pgjdbc PgConnection.getTransactionIsolation reads the SHOW text; the
                // server names are lower-case in the session and inside a transaction.
                assertEquals(LEVEL_NAMES[i],
                        queryString(connection, "SHOW TRANSACTION ISOLATION LEVEL"));
                connection.commit();
            }
        }
    }

    @Test
    void noneIsRefused(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertPsqlState("0A000",
                    () -> connection.setTransactionIsolation(Connection.TRANSACTION_NONE));
            assertPsqlState("0A000", () -> connection.setTransactionIsolation(9999));
        }
    }

    @Test
    void noneInsideATransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            assertEquals("1", queryString(connection, "SELECT 1"));
            // pgjdbc PgConnection.setTransactionIsolation checks the transaction state
            // before the level name, so an unsupported level here is 25001, not 0A000.
            assertPsqlState("25001",
                    () -> connection.setTransactionIsolation(Connection.TRANSACTION_NONE));
        }
    }

    @Test
    void isolationInsideATransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            assertEquals("1", queryString(connection, "SELECT 1"));
            assertPsqlState("25001",
                    () -> connection.setTransactionIsolation(Connection.TRANSACTION_SERIALIZABLE));
        }
    }

    @Test
    void readOnlyTransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setReadOnly(true);
            connection.setAutoCommit(false);
            assertTrue(connection.isReadOnly());
            assertPsqlState("25006",
                    () -> update(connection, "CREATE TABLE txn_options_ro_txn (id int)"));
        }
    }

    @Test
    void readOnlyAutocommit(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setReadOnly(true);
            // pgjdbc: autocommit suppresses BEGIN and readOnlyMode=transaction sends no
            // session SQL, so the default read-only flag does not block writes.
            update(connection, "CREATE TABLE txn_options_ro_auto (id int PRIMARY KEY)",
                    "INSERT INTO txn_options_ro_auto VALUES (1)");
            assertEquals(List.of(List.of("1")),
                    rows(connection, "SELECT id FROM txn_options_ro_auto"));
        }
    }

    @Test
    void readOnlyInsideATransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            assertEquals("1", queryString(connection, "SELECT 1"));
            assertPsqlState("25001", () -> connection.setReadOnly(true));
            assertPsqlState("25001", () -> connection.setReadOnly(false));
        }
    }

    @Test
    void readOnlyModeIgnore(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("readOnlyMode", "ignore");
        try (Connection writer = db.connect(properties); Connection peer = db.connect()) {
            writer.setReadOnly(true);
            assertTrue(writer.isReadOnly());
            writer.setAutoCommit(false);
            update(writer, "CREATE TABLE txn_options_ro_ignore (id int)",
                    "INSERT INTO txn_options_ro_ignore VALUES (1)");
            writer.commit();
            assertEquals(List.of(List.of("1")),
                    rows(peer, "SELECT id FROM txn_options_ro_ignore"));
        }
    }

    @Test
    void readOnlyModeAlways(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("readOnlyMode", "always");
        try (Connection connection = db.connect(properties)) {
            connection.setReadOnly(true);
            assertEquals("on", queryString(connection, "SHOW default_transaction_read_only"));
            assertPsqlState("25006",
                    () -> update(connection, "CREATE TABLE txn_options_ro_always (id int)"));
        }
    }

    @Test
    void readOnlyModeAlwaysAcrossAutocommit(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("readOnlyMode", "always");
        try (Connection connection = db.connect(properties)) {
            connection.setReadOnly(true);
            assertPsqlState("25006",
                    () -> update(connection,
                            "CREATE TABLE txn_options_ro_toggle_auto (id int)"));
            // pgjdbc PgConnection.setAutoCommit re-sends the session read-only setting
            // when autocommit changes; the BEGIN of the next transaction stays read only.
            connection.setAutoCommit(false);
            assertEquals("off", queryString(connection, "SHOW default_transaction_read_only"));
            assertPsqlState("25006",
                    () -> update(connection,
                            "CREATE TABLE txn_options_ro_toggle_txn (id int)"));
            connection.setAutoCommit(true);
            assertEquals("on", queryString(connection, "SHOW default_transaction_read_only"));
            assertPsqlState("25006",
                    () -> update(connection,
                            "CREATE TABLE txn_options_ro_toggle_back (id int)"));
        }
    }

    @Test
    void readOnlyProperty(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("readOnly", "true");
        try (Connection connection = db.connect(properties)) {
            assertTrue(connection.isReadOnly());
        }
    }

    @Test
    void closedConnection(TestDatabase db) throws SQLException {
        Connection connection = db.connect();
        connection.close();
        assertPsqlState("08003", () -> connection.getTransactionIsolation());
        assertPsqlState("08003",
                () -> connection.setTransactionIsolation(Connection.TRANSACTION_SERIALIZABLE));
        assertPsqlState("08003", () -> connection.isReadOnly());
        assertPsqlState("08003", () -> connection.setReadOnly(true));
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}