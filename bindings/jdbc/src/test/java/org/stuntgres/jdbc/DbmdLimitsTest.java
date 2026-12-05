package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.stream.Collectors;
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
class DbmdLimitsTest {
    private static final Set<String> LIMITS = Set.of(
            "getMaxBinaryLiteralLength()", "getMaxCharLiteralLength()", "getMaxColumnsInGroupBy()",
            "getMaxColumnsInOrderBy()", "getMaxColumnsInSelect()", "getMaxColumnsInTable()",
            "getMaxConnections()", "getMaxIndexLength()", "getMaxRowSize()",
            "doesMaxRowSizeIncludeBlobs()", "getMaxStatementLength()", "getMaxStatements()",
            "getMaxTablesInSelect()", "getMaxColumnNameLength()", "getMaxCursorNameLength()",
            "getMaxSchemaNameLength()", "getMaxProcedureNameLength()", "getMaxCatalogNameLength()",
            "getMaxTableNameLength()", "getMaxUserNameLength()", "getMaxColumnsInIndex()",
            "getDefaultTransactionIsolation()");

    private static final String[] ISOLATION_NAMES = {
        "read uncommitted", "read committed", "repeatable read", "serializable",
    };
    private static final int[] ISOLATION_LEVELS = {
        Connection.TRANSACTION_READ_UNCOMMITTED, Connection.TRANSACTION_READ_COMMITTED,
        Connection.TRANSACTION_REPEATABLE_READ, Connection.TRANSACTION_SERIALIZABLE,
    };

    @Test
    void everyLimit(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertAll(
                    () -> assertEquals(0, metadata.getMaxBinaryLiteralLength(),
                            "getMaxBinaryLiteralLength"),
                    () -> assertEquals(0, metadata.getMaxCharLiteralLength(),
                            "getMaxCharLiteralLength"),
                    () -> assertEquals(63, metadata.getMaxColumnNameLength(),
                            "getMaxColumnNameLength"),
                    () -> assertEquals(0, metadata.getMaxColumnsInGroupBy(),
                            "getMaxColumnsInGroupBy"),
                    () -> assertEquals(32, metadata.getMaxColumnsInIndex(),
                            "getMaxColumnsInIndex"),
                    () -> assertEquals(0, metadata.getMaxColumnsInOrderBy(),
                            "getMaxColumnsInOrderBy"),
                    () -> assertEquals(0, metadata.getMaxColumnsInSelect(),
                            "getMaxColumnsInSelect"),
                    () -> assertEquals(1600, metadata.getMaxColumnsInTable(),
                            "getMaxColumnsInTable"),
                    () -> assertEquals(8192, metadata.getMaxConnections(),
                            "getMaxConnections"),
                    () -> assertEquals(63, metadata.getMaxCursorNameLength(),
                            "getMaxCursorNameLength"),
                    () -> assertEquals(0, metadata.getMaxIndexLength(),
                            "getMaxIndexLength"),
                    () -> assertEquals(63, metadata.getMaxSchemaNameLength(),
                            "getMaxSchemaNameLength"),
                    () -> assertEquals(63, metadata.getMaxProcedureNameLength(),
                            "getMaxProcedureNameLength"),
                    () -> assertEquals(63, metadata.getMaxCatalogNameLength(),
                            "getMaxCatalogNameLength"),
                    () -> assertEquals(1073741824, metadata.getMaxRowSize(),
                            "getMaxRowSize"),
                    () -> assertEquals(0, metadata.getMaxStatementLength(),
                            "getMaxStatementLength"),
                    () -> assertEquals(0, metadata.getMaxStatements(),
                            "getMaxStatements"),
                    () -> assertEquals(63, metadata.getMaxTableNameLength(),
                            "getMaxTableNameLength"),
                    () -> assertEquals(0, metadata.getMaxTablesInSelect(),
                            "getMaxTablesInSelect"),
                    () -> assertEquals(63, metadata.getMaxUserNameLength(),
                            "getMaxUserNameLength"));
        }
    }

    @Test
    void rowSizeBlobs(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertFalse(metadata.doesMaxRowSizeIncludeBlobs(),
                    "doesMaxRowSizeIncludeBlobs");
        }
    }

    @Test
    void defaultIsolation(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertEquals(Connection.TRANSACTION_READ_COMMITTED,
                    metadata.getDefaultTransactionIsolation(), "default isolation");
            for (int i = 0; i < ISOLATION_NAMES.length; i++) {
                update(connection,
                        "SET default_transaction_isolation TO '" + ISOLATION_NAMES[i] + "'");
                assertEquals(ISOLATION_LEVELS[i], metadata.getDefaultTransactionIsolation(),
                        ISOLATION_NAMES[i]);
            }
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            connection.setAutoCommit(false);
            assertFailedCall(() -> statement.execute("SELECT 1/0"), "22012", "SELECT 1/0");
            assertFailedCall(metadata::getMaxColumnNameLength, "25P02",
                    "getMaxColumnNameLength");
            assertFailedCall(metadata::getMaxCursorNameLength, "25P02",
                    "getMaxCursorNameLength");
            assertFailedCall(metadata::getMaxSchemaNameLength, "25P02",
                    "getMaxSchemaNameLength");
            assertFailedCall(metadata::getMaxProcedureNameLength, "25P02",
                    "getMaxProcedureNameLength");
            assertFailedCall(metadata::getMaxCatalogNameLength, "25P02",
                    "getMaxCatalogNameLength");
            assertFailedCall(metadata::getMaxTableNameLength, "25P02",
                    "getMaxTableNameLength");
            assertFailedCall(metadata::getMaxUserNameLength, "25P02",
                    "getMaxUserNameLength");
            assertFailedCall(metadata::getMaxColumnsInIndex, "25P02",
                    "getMaxColumnsInIndex");
            assertFailedCall(metadata::getDefaultTransactionIsolation, "25P02",
                    "getDefaultTransactionIsolation");
            connection.rollback();
            assertEquals(63, metadata.getMaxColumnNameLength(),
                    "getMaxColumnNameLength after rollback");
            assertEquals(Connection.TRANSACTION_READ_COMMITTED,
                    metadata.getDefaultTransactionIsolation(),
                    "getDefaultTransactionIsolation after rollback");
        }
    }

    @Test
    @Modes({Mode.REFERENCE})
    void closedConnection(TestDatabase db) throws SQLException {
        DatabaseMetaData metadata;
        try (Connection connection = db.connect()) {
            metadata = connection.getMetaData();
        }
        assertEquals(1600, metadata.getMaxColumnsInTable(), "getMaxColumnsInTable");
        SQLException failure = assertSqlState("08003", metadata::getMaxColumnNameLength);
        assertEquals("PSQLException", failure.getClass().getSimpleName(),
                "getMaxColumnNameLength");
    }

    @Test
    void complete(TestDatabase db) throws SQLException, ReflectiveOperationException {
        List<Method> declared = Arrays.stream(PgDatabaseMetaData.class.getDeclaredMethods())
                .filter(method -> Modifier.isPublic(method.getModifiers()))
                .filter(method -> LIMITS.contains(signature(method)))
                .toList();
        assertEquals(22, declared.size(), "limit answers declared by PgDatabaseMetaData");
        Set<Method> expected = new HashSet<>();
        for (Method method : declared) {
            expected.add(DatabaseMetaData.class.getMethod(method.getName(),
                    method.getParameterTypes()));
        }

        Set<Method> exercised = new HashSet<>();
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            for (Method method : expected) {
                exercised.add(invoke(method, metadata));
            }
        }
        assertEquals(expected, exercised, "declared versus exercised JDBC signatures");
        assertEquals(22, exercised.size(), "exercised JDBC signatures");
    }

    private static void assertFailedCall(Executable call, String state, String name) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName(),
                name);
    }

    private static Method invoke(Method method, DatabaseMetaData metadata)
            throws ReflectiveOperationException {
        try {
            method.invoke(metadata);
            return method;
        } catch (InvocationTargetException failure) {
            throw callFailure(method.getName(), failure.getCause());
        }
    }

    private static AssertionError callFailure(String call, Throwable cause) {
        String detail = cause instanceof SQLException sql
                ? " (SQLState " + sql.getSQLState() + ")" : "";
        return new AssertionError(call + detail, cause);
    }

    private static String signature(Method method) {
        return method.getName() + Arrays.stream(method.getParameterTypes())
                .map(Class::getTypeName).collect(Collectors.joining(", ", "(", ")"));
    }
}
