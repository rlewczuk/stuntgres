package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.SQLException;
import java.sql.Savepoint;
import java.sql.Statement;
import java.util.List;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class ConnAutosaveTest {
    @Test
    void never(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            connection.setAutoCommit(false);
            assertPsqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertPsqlState("25P02", () -> statement.execute("SELECT 1"));
            connection.rollback();
            assertEquals("42", queryString(connection, "SELECT 42"));
        }
    }

    @Test
    void always(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(properties("always", false));
                Connection peer = db.connect(); Statement statement = writer.createStatement()) {
            update(writer, "CREATE TABLE autosave_always (id int PRIMARY KEY)");
            writer.setAutoCommit(false);
            update(writer, "INSERT INTO autosave_always VALUES (1)");
            assertPsqlState("22012", () -> statement.execute("SELECT 1/0"));
            update(writer, "INSERT INTO autosave_always VALUES (2)");
            assertEquals(List.of(List.of("1"), List.of("2")),
                    rows(writer, "SELECT id FROM autosave_always ORDER BY id"));
            writer.commit();
            assertEquals(List.of(List.of("1"), List.of("2")),
                    rows(peer, "SELECT id FROM autosave_always ORDER BY id"));
        }
    }

    @Test
    void alwaysWithCleanup(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(properties("always", true));
                Connection peer = db.connect(); Statement statement = writer.createStatement()) {
            update(writer, "CREATE TABLE autosave_cleanup (id int PRIMARY KEY)");
            writer.setAutoCommit(false);
            update(writer, "INSERT INTO autosave_cleanup VALUES (1)");
            assertPsqlState("22012", () -> statement.execute("SELECT 1/0"));
            update(writer, "INSERT INTO autosave_cleanup VALUES (2)");
            assertEquals(List.of(List.of("1"), List.of("2")),
                    rows(writer, "SELECT id FROM autosave_cleanup ORDER BY id"));
            writer.commit();
            assertEquals(List.of(List.of("1"), List.of("2")),
                    rows(peer, "SELECT id FROM autosave_cleanup ORDER BY id"));
        }
    }

    @Test
    void alwaysInAutoCommit(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(properties("always", false));
                Statement statement = connection.createStatement()) {
            assertTrue(connection.getAutoCommit());
            assertPsqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertEquals("42", queryString(connection, "SELECT 42"));
            assertTrue(connection.getAutoCommit());
        }
    }

    @Test
    void conservative(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(properties("conservative", false));
                Statement statement = connection.createStatement()) {
            connection.setAutoCommit(false);
            assertPsqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertPsqlState("25P02", () -> statement.execute("SELECT 1"));
        }
    }

    @Test
    void userSavepointsStillWork(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(properties("always", false));
                Connection peer = db.connect()) {
            update(writer, "CREATE TABLE autosave_user_sp (id int PRIMARY KEY)");
            writer.setAutoCommit(false);
            update(writer, "INSERT INTO autosave_user_sp VALUES (1)");
            Savepoint savepoint = writer.setSavepoint("user_sp");
            update(writer, "INSERT INTO autosave_user_sp VALUES (2)");
            writer.rollback(savepoint);
            assertEquals(List.of(List.of("1")),
                    rows(writer, "SELECT id FROM autosave_user_sp ORDER BY id"));
            writer.commit();
            assertEquals(List.of(List.of("1")),
                    rows(peer, "SELECT id FROM autosave_user_sp ORDER BY id"));
        }
    }

    @Test
    void commitAndRollbackStatements(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(properties("always", true));
                Connection peer = db.connect(); Statement statement = writer.createStatement()) {
            update(writer, "CREATE TABLE autosave_statements (id int PRIMARY KEY)");
            writer.setAutoCommit(false);
            update(writer, "INSERT INTO autosave_statements VALUES (1)");
            statement.execute("COMMIT");
            assertEquals(List.of(List.of("1")),
                    rows(peer, "SELECT id FROM autosave_statements ORDER BY id"));
            update(writer, "INSERT INTO autosave_statements VALUES (2)");
            statement.execute("ROLLBACK");
            assertEquals(List.of(List.of("1")),
                    rows(peer, "SELECT id FROM autosave_statements ORDER BY id"));
            statement.execute("INSERT INTO autosave_statements VALUES (3); COMMIT");
            assertEquals(List.of(List.of("1"), List.of("3")),
                    rows(peer, "SELECT id FROM autosave_statements ORDER BY id"));
            assertFalse(writer.getAutoCommit());
        }
    }

    private static Properties properties(String autosave, boolean cleanupSavepoints) {
        Properties properties = new Properties();
        properties.setProperty("autosave", autosave);
        properties.setProperty("cleanupSavepoints", Boolean.toString(cleanupSavepoints));
        return properties;
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}