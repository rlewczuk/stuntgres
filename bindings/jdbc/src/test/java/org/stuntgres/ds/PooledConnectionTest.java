package org.stuntgres.ds;

import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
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
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

/**
 * The pooled connection and its handles (JDBC-FEATURES 9.1, part POOL-01). The expected
 * event counts, SQLStates and object identities were recorded once with pgjdbc 42.7.13
 * against PostgreSQL 18.6 in {@code probe/pgjdbc-probe.txt}; line numbers below name
 * that recording. Statement handling is the POOL-02 stub here: the handle returns the
 * physical statement unchanged, so a statement's error never reaches the connection
 * listener (see the risk notes of the part plan).
 */
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class PooledConnectionTest {
    @Test
    void handleCloses(TestDatabase db) throws SQLException {
        Connection physical = db.connect();
        PGPooledConnection pool = new PGPooledConnection(physical, true);
        Events events = new Events();
        pool.addConnectionEventListener(events);
        Connection handle = pool.getConnection();
        try {
            handle.close();
            // probe/pgjdbc-probe.txt:4-7
            assertEquals(1, events.closedCount());
            assertEquals(0, events.errorCount());
            assertFalse(physical.isClosed());
            assertTrue(handle.isClosed());
            // probe/pgjdbc-probe.txt:8-9: a closed handle raises 08003.
            assertSqlState("08003", () -> handle.createStatement());
            assertSqlState("08003", () -> handle.getAutoCommit());
            // probe/pgjdbc-probe.txt:10-11: the second close is a no-op.
            handle.close();
            assertEquals(1, events.closedCount());
            assertEquals(0, events.errorCount());
        } finally {
            pool.close();
        }
    }

    @Test
    void secondHandle(TestDatabase db) throws SQLException {
        Connection physical = db.connect();
        PGPooledConnection pool = new PGPooledConnection(physical, true);
        Events events = new Events();
        pool.addConnectionEventListener(events);
        Connection first = pool.getConnection();
        Connection second = null;
        try {
            first.setAutoCommit(false);
            second = pool.getConnection();
            // probe/pgjdbc-probe.txt:13-15: the old handle is closed without an event.
            assertEquals(0, events.closedCount());
            assertEquals(0, events.errorCount());
            assertTrue(first.isClosed());
            // probe/pgjdbc-probe.txt:16
            assertSqlState("08003", () -> first.getAutoCommit());
            // probe/pgjdbc-probe.txt:17: the constructor's autocommit wins.
            assertTrue(second.getAutoCommit());
            // design 9.1: the new handle forwards to the physical connection.
            assertEquals("1", queryString(second, "SELECT 1"));
        } finally {
            if (second != null) {
                second.close();
            }
            pool.close();
        }
    }

    @Test
    void rollbackOnReuse(TestDatabase db) throws SQLException {
        String table = "pooled_reuse_rows";
        Connection physical = db.connect();
        PGPooledConnection pool = new PGPooledConnection(physical, true);
        Connection handle = pool.getConnection();
        Connection next = null;
        try {
            update(handle, "CREATE TABLE " + table + " (id int)");
            handle.setAutoCommit(false);
            update(handle, "INSERT INTO " + table + " VALUES (1)");
            // The uncommitted row is visible inside its own transaction.
            assertEquals("1", count(handle, table));
            next = pool.getConnection();
            // probe/pgjdbc-probe.txt:19: the open transaction was rolled back.
            assertEquals("0", count(next, table));
        } finally {
            if (next != null) {
                next.close();
            }
            pool.close();
        }
    }

    @Test
    void defaultAutoCommit(TestDatabase db) throws SQLException {
        Connection physical = db.connect();
        PGPooledConnection pool = new PGPooledConnection(physical, true);
        Connection handle = pool.getConnection();
        try {
            // probe/pgjdbc-probe.txt:1
            assertTrue(handle.getAutoCommit());
        } finally {
            handle.close();
            pool.close();
        }

        Connection lowered = db.connect();
        lowered.setAutoCommit(false);
        PGPooledConnection falsePool = new PGPooledConnection(lowered, false);
        Connection falseHandle = falsePool.getConnection();
        try {
            // probe/pgjdbc-probe.txt:2
            assertFalse(falseHandle.getAutoCommit());
        } finally {
            falseHandle.close();
            falsePool.close();
        }

        Connection raised = db.connect();
        raised.setAutoCommit(false);
        PGPooledConnection truePool = new PGPooledConnection(raised, true);
        Connection trueHandle = truePool.getConnection();
        try {
            // probe/pgjdbc-probe.txt:3: the physical setting is replaced by the argument.
            assertTrue(trueHandle.getAutoCommit());
        } finally {
            trueHandle.close();
            truePool.close();
        }
    }

    @Test
    void pooledClose(TestDatabase db) throws SQLException {
        Connection physical = db.connect();
        PGPooledConnection pool = new PGPooledConnection(physical, true);
        Events events = new Events();
        pool.addConnectionEventListener(events);
        Connection handle = pool.getConnection();
        try {
            pool.close();
            // probe/pgjdbc-probe.txt:21-24: no event, and the physical connection closes.
            assertEquals(0, events.closedCount());
            assertEquals(0, events.errorCount());
            assertTrue(physical.isClosed());
            assertTrue(handle.isClosed());
            // probe/pgjdbc-probe.txt:25-26: one error event before the throw.
            SQLException thrown = assertSqlState("08003", () -> pool.getConnection());
            assertEquals(1, events.errorCount());
            assertSame(thrown, events.lastError());
            // probe/pgjdbc-probe.txt:28: the second pooled close is a no-op.
            pool.close();
            assertEquals(0, events.closedCount());
            assertEquals(1, events.errorCount());
        } finally {
            pool.close();
        }
    }

    @Test
    void fatalError(TestDatabase db) throws SQLException {
        Connection physical = db.connect();
        PGPooledConnection pool = new PGPooledConnection(physical, true);
        Events events = new Events();
        pool.addConnectionEventListener(events);
        Connection handle = pool.getConnection();
        Connection terminator = db.connect();
        try {
            int pid = ((PGConnection) handle).getBackendPID();
            assertTrue(pid > 0);
            // probe/pgjdbc-probe.txt:29: this is how the recorded fatal error is produced;
            // the SQL helper reads the boolean as 't' (PostgreSQL 18.6).
            assertEquals("t",
                queryString(terminator, "SELECT pg_terminate_backend(" + pid + ")"));
            // pgjdbc 42.7.13 shows 57P01 for the same termination (probe:29); this
            // driver's pq layer reports the lost connection with no server SQLState,
            // mapped to 08006 (Errors.server); 08 is fatal in design 9.1.
            SQLException thrown = assertSqlState("08006",
                () -> handle.setTransactionIsolation(Connection.TRANSACTION_SERIALIZABLE));
            // probe/pgjdbc-probe.txt:30-32: one error event carrying the thrown object.
            assertEquals(1, events.errorCount());
            assertSame(thrown, events.lastError());
            // probe/pgjdbc-probe.txt:34: an explicit close still fires one closed event.
            handle.close();
            assertEquals(1, events.closedCount());
        } finally {
            terminator.close();
            pool.close();
        }
    }

    @Test
    void nonFatalError(TestDatabase db) throws SQLException {
        Connection physical = db.connect();
        PGPooledConnection pool = new PGPooledConnection(physical, true);
        Events events = new Events();
        pool.addConnectionEventListener(events);
        Connection handle = pool.getConnection();
        try {
            // probe/pgjdbc-probe.txt:35-38: a syntax error is not fatal. Under the
            // POOL-01 statement stub the raw statement bypasses the handle, so no event.
            try (Statement statement = handle.createStatement()) {
                assertSqlState("42601", () -> statement.execute("SELECT 1 +"));
            }
            assertEquals(0, events.errorCount());
            // probe/pgjdbc-probe.txt:38: the handle stays usable.
            assertEquals("1", queryString(handle, "SELECT 1"));
            // ConnTxnOptions rejects 999 before sending: PSQLState.NOT_IMPLEMENTED.
            assertSqlState("0A000", () -> handle.setTransactionIsolation(999));
            assertEquals(0, events.errorCount());
            assertFalse(handle.isClosed());
        } finally {
            handle.close();
            pool.close();
        }
    }

    @Test
    void listeners(TestDatabase db) throws SQLException {
        Connection physical = db.connect();
        PGPooledConnection pool = new PGPooledConnection(physical, true);
        Events kept = new Events();
        Events removed = new Events();
        pool.addConnectionEventListener(kept);
        pool.addConnectionEventListener(removed);
        pool.removeConnectionEventListener(removed);
        pool.addStatementEventListener(kept);
        pool.addStatementEventListener(removed);
        pool.removeStatementEventListener(removed);
        Connection handle = pool.getConnection();
        try {
            try (Statement statement = handle.createStatement()) {
                statement.execute("SELECT 1");
            }
            // probe/pgjdbc-probe.txt:39-40: statement listeners are never called.
            assertEquals(0, kept.statementCount());
            assertEquals(0, removed.statementCount());
            handle.close();
            // probe/pgjdbc-probe.txt:39-40: only the kept listener hears the close.
            assertEquals(1, kept.closedCount());
            assertEquals(0, removed.closedCount());
        } finally {
            pool.close();
        }
    }

    @Test
    void objectMethods(TestDatabase db) throws SQLException {
        Connection physical = db.connect();
        Connection otherPhysical = db.connect();
        PGPooledConnection pool = new PGPooledConnection(physical, true);
        PGPooledConnection otherPool = new PGPooledConnection(otherPhysical, true);
        Connection handle = pool.getConnection();
        Connection other = otherPool.getConnection();
        try {
            // probe/pgjdbc-probe.txt:41-43, 53
            assertTrue(handle.equals(handle));
            assertFalse(handle.equals(physical));
            assertFalse(handle.equals((Object) null));
            assertFalse(handle.equals(other));
            // probe/pgjdbc-probe.txt:44-45
            assertEquals(System.identityHashCode(handle), handle.hashCode());
            assertEquals(handle.hashCode(), handle.hashCode());
            // probe/pgjdbc-probe.txt:46-47: the text names the physical connection.
            String text = handle.toString();
            assertFalse(text.isEmpty());
            assertTrue(text.contains(physical.toString()));
            // probe/pgjdbc-probe.txt:48-51: unwrap answers the physical connection.
            assertSame(physical, handle.unwrap(PGConnection.class));
            assertTrue(handle.isWrapperFor(PGConnection.class));
            assertSame(physical, handle.unwrap(Connection.class));
        } finally {
            handle.close();
            other.close();
            pool.close();
            otherPool.close();
        }
    }

    @Test
    void xaRestriction(TestDatabase db) throws SQLException {
        Connection physical = db.connect();
        ActiveBranchPool pool = new ActiveBranchPool(physical, true);
        Events events = new Events();
        pool.addConnectionEventListener(events);
        Connection handle = pool.getConnection();
        try {
            // probe/pgjdbc-probe.txt:57-61: an active branch refuses transaction control.
            assertSqlState("55000", () -> handle.commit());
            assertSqlState("55000", () -> handle.rollback());
            assertSqlState("55000", () -> handle.setAutoCommit(true));
            assertSqlState("55000", () -> handle.setSavepoint());
            // probe/pgjdbc-probe.txt:64-65: no error event, and the handle stays open.
            assertEquals(0, events.errorCount());
            assertFalse(handle.isClosed());
            // probe/pgjdbc-probe.txt:56: getAutoCommit is still answered.
            assertDoesNotThrow(() -> {
                handle.getAutoCommit();
            });
            // probe/pgjdbc-probe.txt:64: other calls still reach the connection.
            assertEquals("1", queryString(handle, "SELECT 1"));
        } finally {
            handle.close();
            pool.close();
        }
    }

    @Test
    void xaFlagOnly(TestDatabase db) throws SQLException {
        Connection physical = db.connect();
        PGPooledConnection pool = new PGPooledConnection(physical, false, true);
        Connection handle = pool.getConnection();
        try {
            // probe/pgjdbc-probe.txt:69: isXA skips setAutoCommit, so false is ignored.
            assertTrue(handle.getAutoCommit());
            // probe/pgjdbc-probe.txt:70-71: the physical autocommit state answers.
            assertSqlState("25P01", () -> handle.commit());
            assertSqlState("25P01", () -> handle.rollback());
            // probe/pgjdbc-probe.txt:73
            assertSqlState("25P01", () -> handle.setSavepoint());
            // probe/pgjdbc-probe.txt:72
            assertDoesNotThrow(() -> {
                handle.setAutoCommit(true);
            });
        } finally {
            handle.close();
            pool.close();
        }
    }

    private static String count(Connection connection, String table) throws SQLException {
        return queryString(connection, "SELECT count(*) FROM " + table);
    }

    /** Collects the events of one pooled connection; it is also a statement listener. */
    private static final class Events implements ConnectionEventListener, StatementEventListener {
        private final List<ConnectionEvent> closed = new ArrayList<>();
        private final List<ConnectionEvent> errors = new ArrayList<>();
        private final List<StatementEvent> statements = new ArrayList<>();

        @Override
        public void connectionClosed(ConnectionEvent event) {
            closed.add(event);
        }

        @Override
        public void connectionErrorOccurred(ConnectionEvent event) {
            errors.add(event);
        }

        @Override
        public void statementClosed(StatementEvent event) {
            statements.add(event);
        }

        @Override
        public void statementErrorOccurred(StatementEvent event) {
            statements.add(event);
        }

        int closedCount() {
            return closed.size();
        }

        int errorCount() {
            return errors.size();
        }

        int statementCount() {
            return statements.size();
        }

        SQLException lastError() {
            return errors.get(errors.size() - 1).getSQLException();
        }
    }

    /** Reports an active XA branch so the handle's 55000 refusals can be observed. */
    private static final class ActiveBranchPool extends PGPooledConnection {
        ActiveBranchPool(Connection physical, boolean autoCommit) {
            super(physical, autoCommit, true);
        }

        @Override
        protected boolean isXaBranchActive() {
            return true;
        }
    }
}