package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.nio.charset.StandardCharsets;
import java.sql.Connection;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.copy.CopyIn;
import org.stuntgres.copy.CopyOperation;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class CopyInTest {
    private static final byte[] ROW_ONE = "1\tone\n".getBytes(StandardCharsets.UTF_8);
    private static final byte[] ROW_TWO = "2\ttwo\n".getBytes(StandardCharsets.UTF_8);

    @Test
    void copyIn(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_in (a int, b text)");
            CopyOperation op = connection.startCopy("COPY copy_in FROM STDIN");
            assertTrue(op.isActive());
            assertEquals(-1L, op.getHandledRowCount());
            CopyIn in = (CopyIn) op;
            in.writeToCopy(ROW_ONE, 0, ROW_ONE.length);
            in.writeToCopy(ROW_TWO, 0, ROW_TWO.length);
            assertEquals(2L, in.endCopy());
            assertFalse(op.isActive());
            assertEquals(2L, op.getHandledRowCount());
            assertEquals("2", queryString(connection, "SELECT count(*) FROM copy_in"));
            assertEquals(List.of(List.of("1", "one"), List.of("2", "two")),
                    rows(connection, "SELECT a, b FROM copy_in ORDER BY a"));
        }
    }

    @Test
    void format(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_format (a int, b text)");
            CopyOperation op = connection.startCopy("COPY copy_format FROM STDIN");
            assertEquals(2, op.getFieldCount());
            assertEquals(0, op.getFormat());
            assertEquals(0, op.getFieldFormat(0));
            op.cancelCopy();
            assertFalse(op.isActive());
        }
    }

    @Test
    void partialRows(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_partial (a int, b text)");
            CopyOperation op = connection.startCopy("COPY copy_partial FROM STDIN");
            CopyIn in = (CopyIn) op;
            byte[] both = "1\tone\n2\ttwo\n".getBytes(StandardCharsets.UTF_8);
            in.writeToCopy(both, 0, 1);
            in.writeToCopy(both, 1, 6);
            in.writeToCopy(both, 7, 5);
            assertEquals(2L, in.endCopy());
            assertEquals("2", queryString(connection, "SELECT count(*) FROM copy_partial"));
        }
    }

    @Test
    void cancelCopy(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_cancel (a int, b text)");
            CopyOperation op = connection.startCopy("COPY copy_cancel FROM STDIN");
            CopyIn in = (CopyIn) op;
            in.writeToCopy(ROW_ONE, 0, ROW_ONE.length);
            op.cancelCopy();
            assertFalse(op.isActive());
            assertEquals(-1L, op.getHandledRowCount());
            assertEquals("0", queryString(connection, "SELECT count(*) FROM copy_cancel"));
            assertEquals("1", queryString(connection, "SELECT 1"));
        }
    }

    @Test
    void serverError(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_error (a int, b text)");
            CopyOperation op = connection.startCopy("COPY copy_error FROM STDIN");
            CopyIn in = (CopyIn) op;
            byte[] bad = "x\tthree\n".getBytes(StandardCharsets.UTF_8);
            in.writeToCopy(bad, 0, bad.length);
            assertSqlState("22P02", () -> in.endCopy());
            assertFalse(op.isActive());
            assertEquals("1", queryString(connection, "SELECT 1"));
            assertEquals("0", queryString(connection, "SELECT count(*) FROM copy_error"));
        }
    }

    @Test
    void statementDuringCopy(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_statement (a int, b text)");
            CopyOperation op = connection.startCopy("COPY copy_statement FROM STDIN");
            CopyIn in = (CopyIn) op;
            assertSqlState("55000", () -> {
                try (Statement statement = connection.createStatement()) {
                    statement.executeQuery("SELECT 1");
                }
            });
            in.writeToCopy(ROW_ONE, 0, ROW_ONE.length);
            in.writeToCopy(ROW_TWO, 0, ROW_TWO.length);
            assertEquals(2L, in.endCopy());
            assertEquals("2", queryString(connection, "SELECT count(*) FROM copy_statement"));
        }
    }

    @Test
    void secondCopyDuringCopy(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_second (a int, b text)");
            CopyOperation op = connection.startCopy("COPY copy_second FROM STDIN");
            CopyIn in = (CopyIn) op;
            assertSqlState("55000", () -> connection.startCopy("COPY copy_second FROM STDIN"));
            in.writeToCopy(ROW_ONE, 0, ROW_ONE.length);
            assertEquals(1L, in.endCopy());
            assertEquals("1", queryString(connection, "SELECT count(*) FROM copy_second"));
        }
    }

    @Test
    void afterEnd(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_after (a int, b text)");
            CopyOperation op = connection.startCopy("COPY copy_after FROM STDIN");
            CopyIn in = (CopyIn) op;
            in.writeToCopy(ROW_ONE, 0, ROW_ONE.length);
            assertEquals(1L, in.endCopy());
            assertSqlState("55000", () -> in.writeToCopy(ROW_TWO, 0, ROW_TWO.length));
            assertSqlState("55000", () -> in.endCopy());
            assertSqlState("55000", op::cancelCopy);
        }
    }

    @Test
    void transaction(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect();
                Connection reader = db.connect()) {
            update(connection, "CREATE TABLE copy_txn (a int)");
            connection.setAutoCommit(false);
            CopyOperation op = connection.startCopy("COPY copy_txn FROM STDIN");
            CopyIn in = (CopyIn) op;
            byte[] one = "1\n".getBytes(StandardCharsets.UTF_8);
            in.writeToCopy(one, 0, one.length);
            assertEquals(1L, in.endCopy());
            connection.rollback();
            assertEquals("0", queryString(reader, "SELECT count(*) FROM copy_txn"));
            connection.setAutoCommit(true);
            CopyOperation second = connection.startCopy("COPY copy_txn FROM STDIN");
            CopyIn in2 = (CopyIn) second;
            byte[] two = "2\n".getBytes(StandardCharsets.UTF_8);
            in2.writeToCopy(two, 0, two.length);
            assertEquals(1L, in2.endCopy());
            assertEquals("1", queryString(reader, "SELECT count(*) FROM copy_txn"));
        }
    }

    @Test
    void notACopy(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            // pgjdbc 42.7.13 CopyManager.copyIn("SELECT 1") -> PSQLException 55000,
            // "Received CommandComplete 'SELECT 1' without an active copy operation" (probe:1).
            assertSqlState(PSQLException.class, "55000", () -> connection.startCopy("SELECT 1"));
            assertEquals("1", queryString(connection, "SELECT 1"));
        }
    }

    @Test
    void startCopySavepointRollbackClearsFirstError(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect();
                Statement statement = connection.createStatement()) {
            update(connection, "CREATE TEMP TABLE copy_abort_key (id int PRIMARY KEY)",
                    "INSERT INTO copy_abort_key (id) VALUES (1)");
            connection.setAutoCommit(false);
            connection.setSavepoint("copy_abort_sp");
            SQLException original = assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            SQLException aborted = assertSqlState("25P02", () -> statement.execute("SELECT 1"));
            assertSame(original, aborted.getCause());

            assertSqlState(PSQLException.class, "55000",
                    () -> connection.startCopy("ROLLBACK TO SAVEPOINT copy_abort_sp"));
            SQLException duplicate = assertSqlState("23505",
                    () -> statement.executeUpdate("INSERT INTO copy_abort_key (id) VALUES (1)"));
            assertNull(duplicate.getCause());
            SQLException abortedAgain = assertSqlState("25P02", () -> statement.execute("SELECT 1"));
            assertSame(duplicate, abortedAgain.getCause());
        }
    }

    @Test
    void closeDuringCopy(TestDatabase db) throws SQLException {
        try (Connection reader = db.connect()) {
            PgConnection victim = (PgConnection) db.connect();
            try {
                update(victim, "CREATE TABLE copy_close (a int)");
                CopyOperation op = victim.startCopy("COPY copy_close FROM STDIN");
                CopyIn in = (CopyIn) op;
                byte[] one = "1\n".getBytes(StandardCharsets.UTF_8);
                in.writeToCopy(one, 0, one.length);
                victim.close();
                assertEquals("0", queryString(reader, "SELECT count(*) FROM copy_close"));
            } finally {
                victim.close();
            }
        }
    }
}