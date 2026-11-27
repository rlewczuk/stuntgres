package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.PqResult;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER})
class StmtCompositeKeyRoutingTest {
    @Test
    void compositeReturnsOrdinaryRowsAndCounts(TestDatabase db) throws SQLException {
        try (var connection = db.connect();
                var statement = (PgStatement) connection.createStatement()) {
            statement.execute("CREATE TEMP TABLE routing_rows (id int)");
            statement.executeUpdate("INSERT INTO routing_rows VALUES (1), (2)");

            statement.connection.lock.lock();
            try {
                statement.runText("UPDATE routing_rows SET id = 11 WHERE id = 1;"
                        + " /* count only */;"
                        + " UPDATE routing_rows SET id = 22 WHERE id = 2 RETURNING id",
                        new String[] {"id"});
                assertTrue(statement.keyParts.isEmpty(), "ordinary SQL must not capture keys");
            } finally {
                statement.connection.lock.unlock();
            }

            ResultSet first = assertRow(statement, 11);
            assertFalse(statement.getMoreResults());
            assertTrue(first.isClosed());
            assertNull(statement.getResultSet());
            assertEquals(0, statement.getUpdateCount());
            assertEquals(0, statement.getLargeUpdateCount());
            assertTrue(statement.getMoreResults());
            ResultSet last = assertRow(statement, 22);
            assertFalse(statement.getMoreResults());
            assertTrue(last.isClosed());
            assertNull(statement.getResultSet());
            assertEquals(-1, statement.getUpdateCount());
            assertEquals(-1, statement.getLargeUpdateCount());
        }
    }

    @Test
    void singleCommandStillCapturesIncludingZeroRows(TestDatabase db) throws SQLException {
        try (var connection = db.connect();
                var statement = (PgStatement) connection.createStatement()) {
            statement.execute("CREATE TEMP TABLE routing_rows (id int)");
            statement.executeUpdate("INSERT INTO routing_rows VALUES (1)");

            PqResult captured =
                capture(statement, "UPDATE routing_rows SET id = 11 WHERE id = 1;  ");
            assertEquals(1, captured.rowCount());
            assertEquals("11", captured.string(0, 0));
            assertNull(statement.getResultSet());
            assertEquals(1, statement.getLargeUpdateCount());

            PqResult empty = capture(statement, "UPDATE routing_rows SET id = 22 WHERE id = 99");
            assertEquals(0, empty.rowCount());
            assertNull(statement.getResultSet());
            assertEquals(0, statement.getLargeUpdateCount());

            assertTrue(statement.execute("UPDATE routing_rows SET id = 22 RETURNING id"));
            assertRow(statement, 22);
        }
    }

    private static PqResult capture(PgStatement statement, String sql) throws SQLException {
        statement.connection.lock.lock();
        try {
            statement.runText(sql, new String[] {"id"});
            assertEquals(1, statement.keyParts.size());
            PqResult result = statement.keyParts.get(0);
            assertEquals(1, result.columnCount());
            assertEquals("id", result.fieldName(0));
            assertEquals(23, result.typeOid(0));
            return result;
        } finally {
            statement.connection.lock.unlock();
        }
    }

    private static ResultSet assertRow(PgStatement statement, int value) throws SQLException {
        ResultSet rows = statement.getResultSet();
        assertNotNull(rows);
        assertSame(rows, statement.getResultSet());
        assertEquals(-1, statement.getUpdateCount());
        assertEquals(-1, statement.getLargeUpdateCount());
        assertEquals(1, rows.getMetaData().getColumnCount());
        assertEquals("id", rows.getMetaData().getColumnLabel(1));
        assertEquals(Types.INTEGER, rows.getMetaData().getColumnType(1));
        assertTrue(rows.next());
        assertEquals(value, rows.getInt(1));
        assertFalse(rows.next());
        return rows;
    }
}
