package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.SQLException;
import java.sql.SQLWarning;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class StmtRunTest {
    @Test
    void executeReturnsTrueForRows(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertTrue(statement.execute("SELECT 1"));
            assertFalse(statement.execute("CREATE TABLE t(a int)"));
            assertFalse(statement.execute("INSERT INTO t VALUES (1)"));
        }
    }

    @Test
    void serverErrorIsMapped(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertPsqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertPsqlState("42601", () -> statement.execute("SELECT 1 FROM"));
        }
    }

    @Test
    void connectionSurvivesAnError(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertPsqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertTrue(statement.execute("SELECT 1"));
        }
    }

    @Test
    void noticesBecomeWarnings(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertFalse(statement.execute("DO $$ BEGIN "
                    + "RAISE NOTICE 'n1'; RAISE WARNING 'w1'; END $$"));
            SQLWarning notice = statement.getWarnings();
            assertNotNull(notice);
            assertEquals("n1", notice.getMessage());
            SQLWarning warning = notice.getNextWarning();
            assertNotNull(warning);
            assertEquals("w1", warning.getMessage());
            assertNull(warning.getNextWarning());

            assertTrue(statement.execute("SELECT 1"));
            assertNull(statement.getWarnings());
        }
    }

    @Test
    void nulInText(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertPsqlState("08P01", () -> statement.execute("SELECT 1 \u0000"));
            assertTrue(statement.execute("SELECT 1"));
        }
    }

    @Test
    void copyOutIsRefused(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertFalse(statement.execute("CREATE TEMP TABLE t(a int)"));
            assertFalse(statement.execute("INSERT INTO t VALUES (1), (2)"));
            assertPsqlState("0A000", () -> statement.execute("COPY t TO STDOUT"));
            assertTrue(statement.execute("SELECT 1"));
        }
    }

    @Test
    void copyInIsRefused(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertFalse(statement.execute("CREATE TEMP TABLE t(a int)"));
            assertPsqlState("57014", () -> statement.execute("COPY t FROM STDIN"));
            assertTrue(statement.execute("SELECT 1"));
        }
    }

    @Test
    void emptyText(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertFalse(statement.execute(""));
            assertFalse(statement.execute(";"));
        }
    }

    @Test
    void escapeProcessing(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertTrue(statement.execute("SELECT {fn abs(-1)}"));
        }
    }

    @Test
    void closedStatement(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            Statement statement = connection.createStatement();
            try (statement) {
                statement.close();
                assertPsqlState("55000", () -> statement.execute("SELECT 1"));
            }
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void nullText(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
             Statement statement = connection.createStatement()) {
            assertPsqlState("22023", () -> statement.execute(null));
            assertTrue(statement.execute("SELECT 1"));
        }
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}
