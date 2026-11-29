package org.stuntgres.ds;

import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.lang.reflect.Proxy;
import java.sql.CallableStatement;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.ArrayList;
import java.util.List;
import javax.sql.ConnectionEvent;
import javax.sql.ConnectionEventListener;
import javax.sql.StatementEvent;
import javax.sql.StatementEventListener;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGConnection;
import org.stuntgres.PGStatement;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

/**
 * Statement handles of a pooled connection (JDBC-FEATURES 9.1, part POOL-02). The expected
 * SQLStates, event counts and object identities were recorded with pgjdbc 42.7.13 against
 * PostgreSQL 18.6 (probe/pgjdbc-probe.txt, line numbers below); tables drop in finally.
 */
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class PooledStatementTest {
    @Test
    void getConnection(TestDatabase db) throws SQLException {
        Connection physical = db.connect();
        PGPooledConnection pool = new PGPooledConnection(physical, true);
        try (Connection handle = pool.getConnection();
                Statement plain = handle.createStatement();
                PreparedStatement prepared = handle.prepareStatement("SELECT 1");
                CallableStatement callable = handle.prepareCall("{? = call abs(?)}")) {
            // probe/pgjdbc-probe.txt:1-11, 78: proxies, handle, PGStatement, not prepared.
            assertTrue(Proxy.isProxyClass(plain.getClass()));
            assertTrue(Proxy.isProxyClass(prepared.getClass()));
            assertTrue(Proxy.isProxyClass(callable.getClass()));
            assertTrue(Proxy.isProxyClass(plain.getConnection().getClass()));
            assertSame(handle, plain.getConnection());
            assertSame(handle, prepared.getConnection());
            assertSame(handle, callable.getConnection());
            assertTrue(plain instanceof PGStatement);
            assertTrue(prepared instanceof PGStatement);
            assertTrue(callable instanceof PGStatement);
            assertTrue(prepared instanceof PreparedStatement);
            assertTrue(callable instanceof CallableStatement);
            assertFalse(plain instanceof PreparedStatement);
            try (ResultSet rs = plain.executeQuery("SELECT 1")) {
                // probe/pgjdbc-probe.txt:15-18: the physical statement and connection.
                assertNotSame(plain, rs.getStatement());
                assertFalse(Proxy.isProxyClass(rs.getStatement().getClass()));
                assertNotSame(handle, rs.getStatement().getConnection());
                assertFalse(Proxy.isProxyClass(rs.getStatement().getConnection().getClass()));
                assertSame(physical, rs.getStatement().getConnection());
            }
        } finally {
            pool.close();
        }
    }

    @Test
    void closedHandle(TestDatabase db) throws SQLException {
        PGPooledConnection pool = new PGPooledConnection(db.connect(), true);
        Events events = listen(pool);
        {
            Connection handle = pool.getConnection();
            Statement statement = handle.createStatement();
            try {
                statement.close();
                // probe/pgjdbc-probe.txt:34-38: close, double close, other calls 55000.
                assertTrue(statement.isClosed());
                assertDoesNotThrow(() -> statement.close());
                assertSqlState("55000", () -> statement.execute("SELECT 1"));
                assertSqlState("55000", () -> statement.getConnection());
                assertTrue(statement.isClosed());
                // probe/pgjdbc-probe.txt:39-41, design 9.1: no event, handle usable.
                assertEquals(0, events.errorCount());
                assertFalse(handle.isClosed());
                assertEquals("1", queryString(handle, "SELECT 1"));
                assertEquals(0, events.statementCount());
            } finally {
                statement.close();
                handle.close();
                pool.close();
            }
        }

        pool = new PGPooledConnection(db.connect(), true);
        events = listen(pool);
        {
            Connection handle = pool.getConnection();
            Statement statement = handle.createStatement();
            PreparedStatement prepared = handle.prepareStatement("SELECT ?");
            try {
                prepared.setInt(1, 7);
                handle.close();
                // probe/pgjdbc-probe.txt:42-45: survives the close, no connection.
                assertFalse(statement.isClosed());
                assertNull(statement.getConnection());
                assertEquals("1", oneString(statement, "SELECT 1"));
                // probe/pgjdbc-probe.txt:46: the prepared statement still executes.
                try (ResultSet result = prepared.executeQuery()) {
                    assertTrue(result.next());
                    assertEquals(7, result.getInt(1));
                }
                // probe/pgjdbc-probe.txt:47-50: no error, one close event, close no-op.
                assertFalse(statement.isClosed());
                assertEquals(0, events.errorCount());
                assertEquals(1, events.closedCount());
                assertDoesNotThrow(() -> statement.close());
            } finally {
                prepared.close();
                statement.close();
                handle.close();
                pool.close();
            }
        }

        pool = new PGPooledConnection(db.connect(), true);
        events = listen(pool);
        try (Connection handle = pool.getConnection()) {
            Statement statement = handle.createStatement();
            PreparedStatement prepared = handle.prepareStatement("SELECT ?");
            prepared.setInt(1, 7);
            pool.close();
            // probe/pgjdbc-probe.txt:51-57: open statement, null connection, two 08003.
            assertNull(statement.getConnection());
            assertSqlState("08003", () -> statement.execute("SELECT 1"));
            assertSqlState("08003", () -> prepared.executeQuery());
            assertEquals(2, events.errorCount());
            assertEquals("08003", events.lastError().getSQLState());
            assertFalse(statement.isClosed());
        } finally {
            pool.close();
        }
    }

    @Test
    void works(TestDatabase db) throws SQLException {
        String table = "pooled_statement_handle_rows";
        PGPooledConnection pool = new PGPooledConnection(db.connect(), true);
        Events events = listen(pool);
        try (Connection handle = pool.getConnection()) {
            try {
                update(handle, "DROP TABLE IF EXISTS " + table,
                        "CREATE TABLE " + table + " (id int)");
                String insert = "INSERT INTO " + table + " VALUES (?)";
                try (Statement statement = handle.createStatement();
                        PreparedStatement bad = handle.prepareStatement("SELECT 1 +")) {
                    // probe/pgjdbc-probe.txt:41, 45, 68
                    assertEquals("1", oneString(statement, "SELECT 1"));
                    try (PreparedStatement prepared = handle.prepareStatement(insert)) {
                        prepared.setInt(1, 41);
                        // probe/pgjdbc-probe.txt:72-73: one update, then a two-row batch.
                        assertEquals(1, prepared.executeUpdate());
                        prepared.setInt(1, 42);
                        prepared.addBatch();
                        prepared.addBatch();
                        assertEquals(2, prepared.executeBatch().length);
                    }
                    // probe/pgjdbc-probe.txt:65-68, 74-76: rows/sum/threshold; 42601.
                    assertEquals("3", oneString(statement, "SELECT count(*) FROM " + table));
                    assertEquals("125", oneString(statement, "SELECT sum(id) FROM " + table));
                    assertEquals(5, ((PGStatement) statement).getPrepareThreshold());
                    assertSqlState("42601", () -> statement.execute("SELECT 1 +"));
                    assertEquals(0, events.errorCount());
                    assertEquals("1", oneString(statement, "SELECT 1"));
                    // probe/pgjdbc-probe.txt:69-71: and neither is a prepared one.
                    assertSqlState("42601", () -> bad.executeQuery());
                    assertEquals(0, events.errorCount());
                }
                // design 9.1: statement listeners are accepted and never called.
                assertEquals(0, events.statementCount());
            } finally {
                update(handle, "DROP TABLE IF EXISTS " + table);
            }
        } finally {
            pool.close();
        }
    }

    @Test
    void unwrap(TestDatabase db) throws SQLException {
        PGPooledConnection pool = new PGPooledConnection(db.connect(), true);
        try (Connection handle = pool.getConnection();
                Statement statement = handle.createStatement()) {
            Object pg = statement.unwrap(PGStatement.class);
            Object plain = statement.unwrap(Statement.class);
            // probe/pgjdbc-probe.txt:14, 27-32: physical statement; wrappers.
            assertFalse(Proxy.isProxyClass(pg.getClass()));
            assertSame(pg, plain);
            assertSame(plain, statement.unwrap(Statement.class));
            assertNotSame(statement, plain);
            assertTrue(statement.isWrapperFor(PGStatement.class));
            assertTrue(statement.isWrapperFor(Statement.class));
            assertFalse(statement.isWrapperFor(Connection.class));
            // probe/pgjdbc-probe.txt:33: plain SQLException, no SQLState; no listener (9.1).
            assertSqlState(SQLException.class, null, () -> statement.unwrap(Runnable.class));
        } finally {
            pool.close();
        }
    }

    @Test
    void objectMethods(TestDatabase db) throws SQLException {
        PGPooledConnection pool = new PGPooledConnection(db.connect(), true);
        try (Connection handle = pool.getConnection();
                Statement statement = handle.createStatement();
                Statement other = handle.createStatement()) {
            // probe/pgjdbc-probe.txt:19-26: identity equality, hash, pooled toString.
            assertTrue(statement.equals(statement));
            assertFalse(statement.equals(other));
            assertFalse(statement.equals(statement.unwrap(Statement.class)));
            assertEquals(System.identityHashCode(statement), statement.hashCode());
            assertEquals(statement.hashCode(), statement.hashCode());
            String text = statement.toString();
            assertTrue(text.startsWith("Pooled statement wrapping physical statement "));
            assertTrue(text.endsWith(statement.unwrap(Statement.class).toString()));
        } finally {
            pool.close();
        }
    }

    @Test
    void fatalError(TestDatabase db) throws SQLException {
        PGPooledConnection pool = new PGPooledConnection(db.connect(), true);
        Events events = listen(pool);
        try (Connection handle = pool.getConnection();
                Connection terminator = db.connect();
                Statement statement = handle.createStatement()) {
            // probe/pgjdbc-probe.txt:58-59: terminate; 57P01 pgjdbc, 08006 here.
            int pid = ((PGConnection) handle).getBackendPID();
            assertTrue(pid > 0);
            assertEquals("t",
                    queryString(terminator, "SELECT pg_terminate_backend(" + pid + ")"));
            SQLException thrown = assertSqlState("08006", () -> statement.execute("SELECT 1"));
            // probe/pgjdbc-probe.txt:60-63: one event, same object; statement open.
            assertEquals(1, events.errorCount());
            assertSame(thrown, events.lastError());
            assertFalse(statement.isClosed());
        } finally {
            pool.close();
        }
    }

    /** Reads the first cell of the first row through a statement handle. */
    private static String oneString(Statement statement, String sql) throws SQLException {
        try (ResultSet result = statement.executeQuery(sql)) {
            assertTrue(result.next());
            return result.getString(1);
        }
    }

    /** Registers one listener object for connection and statement events. */
    private static Events listen(PGPooledConnection pool) {
        Events events = new Events();
        pool.addConnectionEventListener(events);
        pool.addStatementEventListener(events);
        return events;
    }

    /** Collects the events of one pooled connection; it is also a statement listener. */
    private static final class Events implements ConnectionEventListener, StatementEventListener {
        private final List<ConnectionEvent> closed = new ArrayList<>();
        private final List<ConnectionEvent> errors = new ArrayList<>();
        private final List<StatementEvent> statements = new ArrayList<>();

        @Override
        public void connectionClosed(ConnectionEvent event) { closed.add(event); }
        @Override
        public void connectionErrorOccurred(ConnectionEvent event) { errors.add(event); }
        @Override
        public void statementClosed(StatementEvent event) { statements.add(event); }
        @Override
        public void statementErrorOccurred(StatementEvent event) { statements.add(event); }

        int closedCount() { return closed.size(); }
        int errorCount() { return errors.size(); }
        int statementCount() { return statements.size(); }
        SQLException lastError() { return errors.get(errors.size() - 1).getSQLException(); }
    }
}