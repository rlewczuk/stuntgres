package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.SQLException;
import java.sql.SQLWarning;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGProperty;
import org.stuntgres.core.ConversionContext;
import org.stuntgres.core.NativeSql;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.ServerErrorMessage;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnOwnSqlTest {
    private static final String BOUND_QUERY = "SELECT $1::int4 + 1";
    private static final String SET_LATIN1 = "SET client_encoding = 'LATIN1'";
    private static final String SESSION_CHANGED =
        "The session changed client_encoding or DateStyle; the connection was closed.";

    @Test
    void execOwnReturnsTheResult(TestDatabase db) throws SQLException {
        PqResult result;
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                result = connection.execOwn("SELECT 1");
            } finally {
                connection.lock.unlock();
            }
        }
        assertEquals(1, result.rowCount());
        assertEquals("1", result.string(0, 0));
    }

    @Test
    void execOwnMapsErrors(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                PSQLException failure = assertSqlState(PSQLException.class, "22012",
                    () -> connection.execOwn("SELECT 1/0"));
                ServerErrorMessage diagnostic = failure.getServerErrorMessage();
                assertNotNull(diagnostic);
                assertEquals("division by zero", diagnostic.getMessage());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void queryOwnBindsText(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                assertEquals("42", connection.queryOwn(BOUND_QUERY, "41").string(0, 0));
                PqResult result = connection.queryOwn(BOUND_QUERY, (String) null);
                assertTrue(result.isNull(0, 0));
                assertNull(result.string(0, 0));
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void noticesGoToTheConnection(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                PqResult result = connection.execOwn("DO $$ BEGIN RAISE NOTICE 'n1'; END $$");
                assertEquals(ExecStatus.COMMAND_OK, result.status());
                SQLWarning warning = connection.getWarnings();
                assertNotNull(warning);
                assertEquals("n1", warning.getMessage());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void pendingNoticesReachConnectionOnPqFailure(TestDatabase db)
            throws SQLException, PqException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                // Bypass own SQL so the notice stays in pq's queue.
                PqResult result =
                    connection.pq().exec("DO $$ BEGIN RAISE NOTICE 'pending notice'; END $$");
                assertEquals(ExecStatus.COMMAND_OK, result.status());
                PSQLException failure = assertSqlState(PSQLException.class, "22023",
                    () -> connection.queryOwn("SELECT $1::text", "a\0b"));
                assertEquals(PqException.BAD_ARGUMENT,
                    assertInstanceOf(PqException.class, failure.getCause()).kind());
                SQLWarning warning = connection.getWarnings();
                assertNotNull(warning);
                assertEquals("pending notice", warning.getMessage());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void failedWarningDeliveryDoesNotReplaceOwnSqlDiagnostic(TestDatabase db)
            throws SQLException, PqException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                AssertionError deliveryFailure = new AssertionError("warning delivery failed");
                connection.addWarning(new SQLWarning() {
                    @Override
                    public void setNextWarning(SQLWarning warning) {
                        throw deliveryFailure;
                    }
                });
                connection.pq().exec("DO $$ BEGIN RAISE NOTICE 'queued notice'; END $$");

                PSQLException failure = assertSqlState(PSQLException.class, "22023",
                    () -> connection.execOwn("SELECT '\0'"));
                PqException cause = assertInstanceOf(PqException.class, failure.getCause());
                assertEquals(PqException.BAD_ARGUMENT, cause.kind());
                assertEquals("the statement contains a NUL character", failure.getMessage());
                assertEquals(failure.getMessage(), cause.getMessage());
                assertArrayEquals(new Throwable[] {deliveryFailure}, failure.getSuppressed());

                connection.clearWarnings();
                assertEquals("42", connection.execOwn("SELECT 42").string(0, 0));
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void noImplicitBegin(TestDatabase db) throws SQLException, PqException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                connection.execOwn("SELECT 1");
                assertEquals(TransactionStatus.IDLE, connection.pq().transactionStatus());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void sessionCheckClosesOnDateStyle(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                connection.execOwn("SET DateStyle = 'German'");
                PSQLException failure = assertSqlState(PSQLException.class, "08006",
                    connection::checkSession);
                assertEquals(SESSION_CHANGED, failure.getMessage());
                assertTrue(connection.isClosed());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void sessionCheckAllowsEncodingChangeWhenPermitted(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("allowEncodingChanges", "true");
        try (PgConnection connection = (PgConnection) db.connect(properties)) {
            connection.lock.lock();
            try {
                connection.execOwn(SET_LATIN1);
                connection.checkSession();
                assertFalse(connection.isClosed());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void standardConformingStringsIsCached(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                assertTrue(connection.standardConformingStrings());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void conversionContextCarriesProperties(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("stringtype", "unspecified");
        properties.setProperty("convertBooleanToNumeric", "true");
        try (PgConnection connection = (PgConnection) db.connect(properties)) {
            connection.lock.lock();
            try {
                ConversionContext context = connection.conversionContext();
                assertTrue(context.stringTypeUnspecified());
                assertTrue(context.convertBooleanToNumeric());
                assertNotNull(context.types());
                assertSame(connection.typeLookup(), context.types());
                ConversionContext next = connection.conversionContext();
                assertNotSame(context, next);
                assertSame(context.types(), next.types());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void defaultExecutionHooksRefreshTheSession(TestDatabase db) throws SQLException, PqException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                assertEquals("BEGIN", connection.beginSql());
                String sql = "SET standard_conforming_strings = off";
                NativeStatement statement = NativeSql.parse(sql,
                    connection.standardConformingStrings(), false, new String[0],
                    PGProperty.QUOTE_RETURNING_IDENTIFIERS.getBoolean(connection.info)).get(0);
                int token = connection.beginExecute(statement, false);
                assertEquals(0, token);
                assertEquals(TransactionStatus.IDLE, connection.pq().transactionStatus());
                connection.execOwn(sql);
                assertTrue(connection.standardConformingStrings());
                connection.endExecute(token, false);
                assertFalse(connection.standardConformingStrings());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void defaultExecutionHookRejectsEncodingChangeAfterFailure(TestDatabase db)
            throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                connection.execOwn(SET_LATIN1);
                PSQLException failure = assertSqlState(PSQLException.class, "08006",
                    () -> connection.endExecute(0, true));
                assertEquals(SESSION_CHANGED, failure.getMessage());
                assertTrue(connection.isClosed());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void queryOwnLeavesTheTransactionFailed(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                connection.execOwn("BEGIN");
                assertSqlState(PSQLException.class, "22012",
                    () -> connection.execOwn("SELECT 1/0"));
                assertSqlState(PSQLException.class, "25P02",
                    () -> connection.queryOwn(BOUND_QUERY, "41"));
                connection.execOwn("ROLLBACK");
            } finally {
                connection.lock.unlock();
            }
        }
    }
}
