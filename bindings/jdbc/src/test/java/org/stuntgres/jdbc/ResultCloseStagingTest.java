package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqResult;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class ResultCloseStagingTest {
    @Test
    @Modes(Mode.REFERENCE)
    void referenceResultCloseLeavesSiblingAndStatementsOpen(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement();
                Statement siblingStatement = connection.createStatement();
                ResultSet result = statement.executeQuery("SELECT 1 AS value");
                ResultSet sibling = siblingStatement.executeQuery("SELECT 2 AS value")) {
            assertFalse(result.isClosed());
            assertFalse(sibling.isClosed());
            assertSingleRow(result, 1);

            closeAndAssertClosed(result);
            assertFalse(sibling.isClosed());
            assertFalse(statement.isClosed());

            closeAndAssertClosed(result);
            assertFalse(sibling.isClosed());
            assertFalse(statement.isClosed());
            assertFalse(siblingStatement.isClosed());
            assertSingleRow(sibling, 2);
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void bindingResultCloseLeavesSiblingAndStatementOpen(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect();
                PgStatement statement = (PgStatement) connection.createStatement()) {
            PqResultData rows = new PqResultData(selectOne(connection));
            assertEquals("1", rows.string(0, 0));
            assertHolderShapes(rows);
            MemoryResultData siblingRows = memoryRow("2");
            MemoryResultData ownerlessRows = memoryRow("3");
            int holdability = connection.getHoldability();
            try (PgResultSet result = newResult(statement, connection, rows, holdability);
                    PgResultSet sibling = newResult(statement, connection, siblingRows, holdability);
                    PgResultSet ownerless = newResult(null, connection, ownerlessRows, holdability)) {
                assertOwner(result, statement, connection, rows);
                assertOwner(sibling, statement, connection, siblingRows);
                assertOwner(ownerless, null, connection, ownerlessRows);
                connection.lock.lock();
                try {
                    assertTrue(statement.openResultSets.isEmpty());
                    statement.openResultSets.add(result);
                    statement.openResultSets.add(sibling);
                } finally {
                    connection.lock.unlock();
                }

                assertFalse(result.isClosed());
                assertFalse(sibling.isClosed());
                assertFalse(ownerless.isClosed());

                closeAndAssertClosed(result);
                assertOwner(result, statement, connection, null);
                assertMembers(statement, sibling);
                assertFalse(sibling.isClosed());
                assertFalse(statement.isClosed());

                closeAndAssertClosed(result);
                assertOwner(result, statement, connection, null);
                assertOwner(sibling, statement, connection, siblingRows);
                assertMembers(statement, sibling);
                assertFalse(sibling.isClosed());
                assertFalse(statement.isClosed());
                assertFalse(ownerless.isClosed());

                closeAndAssertClosed(ownerless);
                closeAndAssertClosed(ownerless);
                assertOwner(ownerless, null, connection, null);
                assertMembers(statement, sibling);
                assertFalse(sibling.isClosed());
                assertFalse(statement.isClosed());
                assertFalse(connection.isClosed());
                assertEquals("1", rows.string(0, 0));
                selectOne(connection);
                closeAndAssertClosed(sibling);
                assertMembers(statement);
            }
        }
    }

    private static void assertHolderShapes(ResultData rows) {
        StmtResult rowResult = new StmtResult(rows);
        assertSame(rows, rowResult.rows);
        assertEquals(-1L, rowResult.count);
        assertNull(rowResult.resultSet);

        StmtResult updateResult = new StmtResult(4_294_967_299L);
        assertNull(updateResult.rows);
        assertEquals(4_294_967_299L, updateResult.count);
        assertNull(updateResult.resultSet);
    }

    private static void assertOwner(PgResultSet result, StmtCore statement,
            PgConnection connection, ResultData rows) {
        connection.lock.lock();
        try {
            assertSame(statement, result.statement);
            assertSame(connection, result.connection);
            assertSame(rows, result.data);
        } finally {
            connection.lock.unlock();
        }
    }

    private static void assertMembers(StmtCore statement, PgResultSet... expected) {
        PgConnection connection = statement.connection;
        connection.lock.lock();
        try {
            assertEquals(List.of(expected), statement.openResultSets);
        } finally {
            connection.lock.unlock();
        }
    }

    private static void assertSingleRow(ResultSet result, int value) throws SQLException {
        assertTrue(result.next());
        assertEquals(value, result.getInt(1));
        assertFalse(result.next());
    }

    private static void closeAndAssertClosed(ResultSet result) throws SQLException {
        result.close();
        assertTrue(result.isClosed());
    }

    private static PqResult selectOne(PgConnection connection) throws SQLException {
        PqResult result;
        connection.lock.lock();
        try {
            result = connection.execOwn("SELECT 1 AS value");
        } finally {
            connection.lock.unlock();
        }
        assertEquals(ExecStatus.TUPLES_OK, result.status());
        assertEquals(1, result.rowCount());
        assertEquals(1, result.columnCount());
        assertEquals("value", result.fieldName(0));
        assertEquals("1", result.string(0, 0));
        return result;
    }

    private static MemoryResultData memoryRow(String value) {
        return new MemoryResultData(new String[] {"value"}, new int[] {23},
                List.<String[]>of(new String[] {value}));
    }

    private static PgResultSet newResult(StmtCore statement, PgConnection connection,
            ResultData rows, int holdability) {
        return new PgResultSet(statement, connection, rows, ResultSet.TYPE_FORWARD_ONLY,
                ResultSet.CONCUR_READ_ONLY, holdability, 0, 0);
    }
}
