package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.Driver;
import org.stuntgres.PGStatement;
import org.stuntgres.core.DateTimeText;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqResult;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class StmtExtensionsTest {
    @Test
    void infinityConstantsMatchDateTimeText() throws ReflectiveOperationException {
        long positive = PGStatement.class.getField("DATE_POSITIVE_INFINITY").getLong(null);
        assertEquals(9223372036825200000L, positive);
        assertEquals(DateTimeText.POSITIVE_INFINITY, positive);
        assertEquals(DateTimeText.NEGATIVE_INFINITY,
                PGStatement.class.getField("DATE_NEGATIVE_INFINITY").getLong(null));
        assertEquals(DateTimeText.POSITIVE_SMALLER_INFINITY,
                PGStatement.class.getField("DATE_POSITIVE_SMALLER_INFINITY").getLong(null));
        long negativeSmaller =
                PGStatement.class.getField("DATE_NEGATIVE_SMALLER_INFINITY").getLong(null);
        assertEquals(-185543533774800000L, negativeSmaller);
        assertEquals(-PGStatement.DATE_POSITIVE_SMALLER_INFINITY, negativeSmaller);
    }

    @Test
    void wrappersReturnTheOriginalStatement(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect();
                Statement statement = connection.createStatement();
                PreparedStatement prepared = connection.prepareStatement("SELECT 19")) {
            for (Statement receiver : new Statement[] {statement, prepared}) {
                assertWrapper(receiver, PGStatement.class);
                assertWrapper(receiver, PgStatement.class);
                assertWrapper(receiver, Statement.class);
                assertFalse(receiver.isWrapperFor(String.class));
                SQLException error = assertSqlState(SQLException.class, null,
                        () -> receiver.unwrap(String.class));
                assertEquals("Cannot unwrap to java.lang.String", error.getMessage());
            }
            assertFalse(statement.isWrapperFor(PreparedStatement.class));
            assertWrapper(prepared, PreparedStatement.class);
        }
    }

    @Test
    void lastOidBeforeExecutionAndAfterSelectAndInsert(TestDatabase db) throws Exception {
        try (PgConnection connection = (PgConnection) db.connect();
                PgStatement statement = (PgStatement) connection.createStatement()) {
            assertEquals(0L, extensionValue(statement, "getLastOID", Long.class).longValue());
            try (PgResultSet rows = (PgResultSet) statement.executeQuery("SELECT 23")) {
                assertEquals(-1L, extensionValue(statement, "getLastOID", Long.class).longValue());
                assertRows(statement, rows, "23");
            }
            assertFalse(statement.getMoreResults());
            assertEquals(0L, extensionValue(statement, "getLastOID", Long.class).longValue());

            assertEquals(0, statement.executeUpdate(
                    "CREATE TEMP TABLE stmt_extensions_oid (n int)"));
            String insert = "INSERT INTO stmt_extensions_oid (n) VALUES (37)";
            assertEquals(1, statement.executeUpdate(insert));
            long lastOid = extensionValue(statement, "getLastOID", Long.class);
            assertEquals(0L, lastOid);
            assertQueryRows(statement, "SELECT n FROM stmt_extensions_oid", "37");

            // The same ordinary INSERT also reports no tuple OID at the pq boundary.
            connection.lock.lock();
            try {
                PqResult control = connection.pq().exec(insert);
                assertEquals(ExecStatus.COMMAND_OK, control.status());
                assertEquals("1", control.commandTuples());
                assertEquals(control.oidValue(), lastOid);
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void prepareThresholdStartsFromTheConnectionAndIsStatementLocal(TestDatabase db)
            throws Exception {
        Properties caller = new Properties();
        caller.setProperty("user", db.user());
        caller.setProperty("password", db.password());
        try (PgConnection defaults = (PgConnection) db.connect();
                PgStatement statement = (PgStatement) defaults.createStatement();
                PgPreparedStatement prepared = (PgPreparedStatement)
                        defaults.prepareStatement("SELECT 71")) {
            assertTunings(statement, 5, false);
            assertTunings(prepared, 5, false);
        }

        caller.setProperty("prepareThreshold", "11");
        caller.setProperty("adaptiveFetch", "true");
        try (PgConnection configured = (PgConnection) new Driver().connect(db.jdbcUrl(), caller)) {
            caller.setProperty("prepareThreshold", "7");
            caller.setProperty("adaptiveFetch", "false");
            assertEquals("7", configured.info.getProperty("prepareThreshold"));
            assertEquals("false", configured.info.getProperty("adaptiveFetch"));

            try (PgStatement statement = (PgStatement) configured.createStatement();
                    PgPreparedStatement prepared = (PgPreparedStatement)
                            configured.prepareStatement("SELECT 71");
                    PgStatement sibling = (PgStatement) configured.createStatement()) {
                assertTunings(statement, 11, true);
                assertTunings(prepared, 11, true);
                assertQueryRows(statement, "SELECT 71", "71");

                setExtension(statement, "setPrepareThreshold", int.class, 2);
                assertTunings(statement, 2, true);
                assertTunings(sibling, 11, true);
                try (PgStatement fresh = (PgStatement) configured.createStatement()) {
                    assertTunings(fresh, 11, true);
                }
                for (int i = 0; i < 3; i++) {
                    assertQueryRows(statement, "SELECT 71", "71");
                }
            }
        }
    }

    @Test
    void prepareAndAdaptiveFetchAreIndependentStoredFlags(TestDatabase db) throws Exception {
        try (PgConnection connection = (PgConnection) db.connect();
                PgStatement statement = (PgStatement) connection.createStatement()) {
            assertEquals(0, statement.executeUpdate(
                    "CREATE TEMP TABLE stmt_extensions_flags (n int)"));
            assertEquals(2, statement.executeUpdate(
                    "INSERT INTO stmt_extensions_flags (n) VALUES (29), (11)"));
            String query = "SELECT n FROM stmt_extensions_flags ORDER BY n";
            setExtension(statement, "setUseServerPrepare", boolean.class, false);
            setExtension(statement, "setAdaptiveFetch", boolean.class, false);
            assertFlags(statement, false, false);
            assertQueryRows(statement, query, "11", "29");

            setExtension(statement, "setUseServerPrepare", boolean.class, true);
            assertFlags(statement, true, false);
            assertQueryRows(statement, query, "11", "29");

            setExtension(statement, "setAdaptiveFetch", boolean.class, true);
            assertFlags(statement, true, true);
            assertQueryRows(statement, query, "11", "29");

            setExtension(statement, "setUseServerPrepare", boolean.class, false);
            assertFlags(statement, false, true);
            assertQueryRows(statement, query, "11", "29");

            setExtension(statement, "setAdaptiveFetch", boolean.class, false);
            assertFlags(statement, false, false);
            assertEquals(5, extensionValue(statement, "getPrepareThreshold", Integer.class)
                    .intValue());
            assertQueryRows(statement, query, "11", "29");
        }
    }

    private static void assertWrapper(Statement receiver, Class<?> type) throws SQLException {
        assertTrue(receiver.isWrapperFor(type), type.getName());
        assertSame(receiver, receiver.unwrap(type), type.getName());
    }

    private static void assertTunings(PGStatement statement, int threshold, boolean adaptive)
            throws ReflectiveOperationException {
        assertEquals(threshold, extensionValue(statement, "getPrepareThreshold", Integer.class)
                .intValue());
        assertEquals(adaptive, extensionValue(statement, "getAdaptiveFetch", Boolean.class)
                .booleanValue());
    }

    private static void assertFlags(PGStatement statement, boolean prepare, boolean adaptive)
            throws ReflectiveOperationException {
        assertEquals(prepare, extensionValue(statement, "isUseServerPrepare", Boolean.class)
                .booleanValue(), "isUseServerPrepare");
        assertEquals(adaptive, extensionValue(statement, "getAdaptiveFetch", Boolean.class)
                .booleanValue(), "getAdaptiveFetch");
    }

    // Look up extensions on the public interface so the tests compile against its empty stub.
    private static <T> T extensionValue(PGStatement statement, String name, Class<T> type)
            throws ReflectiveOperationException {
        return type.cast(PGStatement.class.getMethod(name).invoke(statement));
    }

    private static void setExtension(PGStatement statement, String name, Class<?> type, Object value)
            throws ReflectiveOperationException {
        PGStatement.class.getMethod(name, type).invoke(statement, value);
    }

    private static void assertQueryRows(PgStatement statement, String sql, String... expected)
            throws SQLException {
        try (PgResultSet rows = (PgResultSet) statement.executeQuery(sql)) {
            assertRows(statement, rows, expected);
        }
    }

    private static void assertRows(PgStatement statement, PgResultSet rows, String... expected) {
        // Inspect the live, statement-owned data without depending on cursor or getter parts.
        statement.connection.lock.lock();
        try {
            assertSame(statement, rows.statement);
            assertEquals(expected.length, rows.data.rowCount());
            assertEquals(1, rows.data.columnCount());
            for (int i = 0; i < expected.length; i++) {
                assertEquals(expected[i], rows.data.string(i, 0));
            }
        } finally {
            statement.connection.lock.unlock();
        }
    }
}
