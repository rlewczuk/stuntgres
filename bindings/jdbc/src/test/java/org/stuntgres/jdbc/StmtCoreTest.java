package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLWarning;
import java.sql.Statement;
import java.util.List;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.PGProperty;
import org.stuntgres.core.Oid;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class StmtCoreTest {
    @Test
    void closeIsIdempotent(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            Statement statement = connection.createStatement();
            try (statement) {
                assertFalse(statement.isClosed());
                statement.close();
                assertTrue(statement.isClosed());
                statement.close();
                assertTrue(statement.isClosed());
            }
        }
    }

    @Test
    void getConnection(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement()) {
            assertSame(connection, statement.getConnection());
        }
    }

    @Test
    void closedStatementRefuses(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            Statement statement = connection.createStatement();
            try (statement) {
                statement.close();
                assertSame(connection, statement.getConnection());
                assertPsqlState("55000", statement::getWarnings);
                statement.clearWarnings();
            }
        }
    }

    @Test
    void statementOfAClosedConnection(TestDatabase db) throws SQLException {
        Connection connection = db.connect();
        try (connection; Statement statement = connection.createStatement()) {
            connection.close();
            assertNull(statement.getWarnings());
        }
    }

    @Test
    void freshStatementHasNoWarnings(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement statement = connection.createStatement()) {
            assertNull(statement.getWarnings());
            statement.clearWarnings();
            assertNull(statement.getWarnings());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void closeClosesBothOpenResultSets(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            int holdability = connection.getHoldability();
            Statement statement = connection.createStatement();
            StmtCore core = (StmtCore) statement;
            try (statement;
                    PgResultSet first = memoryResult(core, connection, holdability, "1");
                    PgResultSet second = memoryResult(core, connection, holdability, "2")) {
                assertNotSame(first, second);
                assertFalse(first.isClosed());
                assertFalse(second.isClosed());
                connection.lock.lock();
                try {
                    core.openResultSets.add(first);
                    core.openResultSets.add(second);
                } finally {
                    connection.lock.unlock();
                }

                statement.close();

                assertTrue(statement.isClosed());
                assertTrue(first.isClosed());
                assertTrue(second.isClosed());
                connection.lock.lock();
                try {
                    assertTrue(core.openResultSets.isEmpty());
                } finally {
                    connection.lock.unlock();
                }
            }
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void checkOpenChecksTheConnectionFirst(TestDatabase db) throws SQLException {
        PgConnection connection = (PgConnection) db.connect();
        try (connection; StmtCore open = (StmtCore) connection.createStatement()) {
            StmtCore closedFirst = (StmtCore) connection.createStatement();
            connection.lock.lock();
            try (closedFirst) {
                open.checkOpen();
                assertEquals(0, open.fetchSize);
                assertEquals(0L, open.timeoutMillis);
                closedFirst.close();
                assertPsqlState("55000", closedFirst::checkOpen);
                connection.close();
                assertFalse(open.isClosed());
                assertPsqlState("08003", open::checkOpen);
                assertPsqlState("08003", closedFirst::checkOpen);
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void initializesAndClearsExecutionState(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        PGProperty.DEFAULT_ROW_FETCH_SIZE.set(properties, 17);
        PGProperty.QUERY_TIMEOUT.set(properties, 3_000_000);
        try (PgConnection connection = (PgConnection) db.connect(properties);
                StmtCore statement = (StmtCore) connection.createStatement(
                        ResultSet.TYPE_SCROLL_INSENSITIVE, ResultSet.CONCUR_UPDATABLE,
                        ResultSet.HOLD_CURSORS_OVER_COMMIT)) {
            connection.lock.lock();
            try {
                assertEquals(ResultSet.TYPE_SCROLL_INSENSITIVE, statement.resultSetType);
                assertEquals(ResultSet.CONCUR_UPDATABLE, statement.resultSetConcurrency);
                assertEquals(ResultSet.HOLD_CURSORS_OVER_COMMIT, statement.resultSetHoldability);
                assertEquals(17, statement.fetchSize);
                assertEquals(3_000_000_000L, statement.timeoutMillis);
                assertEquals(ResultSet.FETCH_FORWARD, statement.fetchDirection);
                assertTrue(statement.escapeProcessing);
                assertEquals(0, statement.maxRows);
                assertEquals(0, statement.maxFieldSize);
                assertFalse(statement.poolable);
                assertFalse(statement.closeOnCompletion);
                assertFalse(statement.executing);
                assertFalse(statement.keysRequested);
                assertEquals(0, statement.resultIndex);
                assertEquals(0L, statement.lastOid);
                assertTrue(statement.results.isEmpty());
                assertTrue(statement.keyParts.isEmpty());

                StmtResult row = new StmtResult(new PqResultData(connection.execOwn("SELECT 1")));
                PgResultSet resultSet = new PgResultSet(statement, connection, row.rows,
                        statement.resultSetType, statement.resultSetConcurrency,
                        statement.resultSetHoldability, 0, 0);
                row.resultSet = resultSet;
                statement.openResultSets.add(resultSet);
                statement.results.add(new StmtResult(1L));
                statement.results.add(row);
                statement.resultIndex = 1;
                statement.keyParts.add(connection.execOwn("SELECT 2"));
                statement.keysRequested = true;
                statement.lastOid = 42L;
                SQLWarning first = new SQLWarning("first");
                SQLWarning second = new SQLWarning("second");
                statement.addWarning(first);
                statement.addWarning(second);
                assertSame(first, statement.getWarnings());
                assertSame(second, first.getNextWarning());
                statement.closeResults();
                assertTrue(resultSet.isClosed());
                assertTrue(statement.openResultSets.isEmpty());
                assertTrue(statement.results.isEmpty());
                assertEquals(0, statement.resultIndex);
                assertTrue(statement.keyParts.isEmpty());
                assertTrue(statement.keysRequested);
                assertEquals(0L, statement.lastOid);
                assertNull(statement.getWarnings());
                SQLWarning next = new SQLWarning("next execution");
                statement.addWarning(next);
                assertSame(next, statement.getWarnings());
                assertNull(second.getNextWarning());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    private static PgResultSet memoryResult(StmtCore statement, PgConnection connection,
            int holdability, String value) {
        MemoryResultData data = new MemoryResultData(new String[] {"value"}, new int[] {Oid.INT4},
                List.<String[]>of(new String[] {value}));
        return new PgResultSet(statement, connection, data, ResultSet.TYPE_FORWARD_ONLY,
                ResultSet.CONCUR_READ_ONLY, holdability, 0, 0);
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}
