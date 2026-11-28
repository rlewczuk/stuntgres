package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.SQLException;
import java.sql.Savepoint;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class ConnSavepointsTest {
    @Test
    void rollbackToSavepoint(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(); Connection peer = db.connect()) {
            update(writer, "CREATE TABLE sp_rollback (id int PRIMARY KEY)");
            writer.setAutoCommit(false);
            update(writer, "INSERT INTO sp_rollback VALUES (1)");
            Savepoint savepoint = writer.setSavepoint();
            update(writer, "INSERT INTO sp_rollback VALUES (2)");
            writer.rollback(savepoint);
            assertEquals(List.of(List.of("1")),
                    rows(writer, "SELECT id FROM sp_rollback ORDER BY id"));
            writer.commit();
            assertEquals(List.of(List.of("1")),
                    rows(peer, "SELECT id FROM sp_rollback ORDER BY id"));
        }
    }

    @Test
    void releaseKeepsRows(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(); Connection peer = db.connect()) {
            update(writer, "CREATE TABLE sp_release (id int PRIMARY KEY)");
            writer.setAutoCommit(false);
            update(writer, "INSERT INTO sp_release VALUES (1)");
            Savepoint savepoint = writer.setSavepoint();
            update(writer, "INSERT INTO sp_release VALUES (2)");
            writer.releaseSavepoint(savepoint);
            assertEquals(List.of(List.of("1"), List.of("2")),
                    rows(writer, "SELECT id FROM sp_release ORDER BY id"));
            assertPsqlState("3B000", () -> writer.rollback(savepoint));
            assertPsqlState("3B000", () -> writer.releaseSavepoint(savepoint));
            assertPsqlState("3B000", savepoint::getSavepointName);
            writer.commit();
            assertEquals(List.of(List.of("1"), List.of("2")),
                    rows(peer, "SELECT id FROM sp_release ORDER BY id"));
        }
    }

    @Test
    void ids(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            Savepoint first = connection.setSavepoint();
            Savepoint second = connection.setSavepoint();
            // pgjdbc 42.7.13 numbers unnamed savepoints from 0 (recorded 2026-11-28 against
            // PostgreSQL 18.6); JDBC-CORE.md 6.4 starts this driver's counter at 1.
            int base = db.mode() == Mode.REFERENCE ? 0 : 1;
            assertEquals(base, first.getSavepointId());
            assertEquals(base + 1, second.getSavepointId());
        }
    }

    @Test
    void named(TestDatabase db) throws SQLException {
        try (Connection writer = db.connect(); Connection peer = db.connect()) {
            update(writer, "CREATE TABLE sp_named (id int PRIMARY KEY)");
            writer.setAutoCommit(false);
            update(writer, "INSERT INTO sp_named VALUES (1)");
            Savepoint savepoint = writer.setSavepoint("my sp");
            assertEquals("my sp", savepoint.getSavepointName());
            assertPsqlState("42809", savepoint::getSavepointId);
            update(writer, "INSERT INTO sp_named VALUES (2)");
            writer.rollback(savepoint);
            assertEquals(List.of(List.of("1")),
                    rows(writer, "SELECT id FROM sp_named ORDER BY id"));
            writer.commit();
            assertEquals(List.of(List.of("1")),
                    rows(peer, "SELECT id FROM sp_named ORDER BY id"));
        }
    }

    @Test
    void unnamedHasNoName(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            Savepoint savepoint = connection.setSavepoint();
            assertPsqlState("42809", savepoint::getSavepointName);
        }
    }

    @Test
    void autoCommitRejects(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertPsqlState("25P01", connection::setSavepoint);
            assertPsqlState("25P01", () -> connection.setSavepoint("x"));
        }
    }

    @Test
    void firstStatementOfATransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            Savepoint savepoint = connection.setSavepoint();
            assertNotNull(savepoint);
            connection.rollback(savepoint);
            assertEquals("1", queryString(connection, "SELECT 1"));
            connection.commit();
            assertFalse(connection.getAutoCommit());
        }
    }

    @Test
    void closedConnection(TestDatabase db) throws SQLException {
        Connection connection = db.connect();
        connection.close();
        assertPsqlState("08003", connection::setSavepoint);
        assertPsqlState("08003", () -> connection.setSavepoint("x"));
    }

    @Test
    void foreignSavepoint(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            Savepoint foreign = new Savepoint() {
                @Override
                public int getSavepointId() {
                    return 99;
                }

                @Override
                public String getSavepointName() {
                    return "foreign";
                }
            };
            assertThrows(ClassCastException.class, () -> connection.rollback(foreign));
            assertThrows(ClassCastException.class,
                    () -> connection.releaseSavepoint(foreign));
        }
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}