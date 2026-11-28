package org.stuntgres.jdbc;

import static java.util.concurrent.TimeUnit.NANOSECONDS;
import static java.util.concurrent.TimeUnit.SECONDS;
import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.testing.Waits;

@DatabaseTest
@ReferenceToo
class ConnValidTest {
    private static final String SLEEP_SQL = "SELECT pg_sleep(30)";

    @Test
    void validConnection(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertTrue(connection.isValid(0));
            assertTrue(connection.isValid(5));
        }
    }

    @Test
    void negativeTimeout(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertPsqlState("22023", () -> connection.isValid(-1));
            assertEquals("1", queryString(connection, "SELECT 1"));
        }
    }

    @Test
    void closedConnection(TestDatabase db) throws SQLException {
        Connection connection = db.connect();
        connection.close();
        assertFalse(connection.isValid(1));
    }

    @Test
    void validInsideAFailedTransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            connection.setAutoCommit(false);
            assertPsqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertTrue(connection.isValid(1));
            assertPsqlState("25P02", () -> statement.execute("SELECT 1"));
            connection.rollback();
            assertEquals("42", queryString(connection, "SELECT 42"));
        }
    }

    @Test
    void validDoesNotBeginATransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            assertTrue(connection.isValid(1));
            // A started transaction would make this setter raise 25001.
            connection.setTransactionIsolation(Connection.TRANSACTION_SERIALIZABLE);
            assertEquals(Connection.TRANSACTION_SERIALIZABLE,
                connection.getTransactionIsolation());
        }
    }

    @Test
    void abortNullExecutor(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            SQLException failure = assertThrows(SQLException.class, () -> connection.abort(null));
            assertNull(failure.getSQLState());
            assertEquals(SQLException.class, failure.getClass());
            assertEquals("1", queryString(connection, "SELECT 1"));
        }
    }

    @Test
    void abortClosesTheConnection(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.abort(Runnable::run);
            assertTrue(connection.isClosed());
            assertSqlState("08003", connection::createStatement);
        }
    }

    @Test
    @Timeout(20)
    void abortInterruptsARunningStatement(TestDatabase db) throws Throwable {
        try (Connection peer = db.connect(); Statement observer = peer.createStatement()) {
            Run run = startRun(db);
            try {
                awaitActivity(observer, run);
                run.requirePending();
                run.target.abort(Runnable::run);
                joinBefore(run.worker, run.witnessDeadline);
                assertTrue(run.finished, "the sleep worker did not finish before the deadline");
                assertTrue(run.finishedAt - run.witnessDeadline < 0,
                    "the sleep outlived the abort witness deadline");
                SQLException failure = assertInstanceOf(SQLException.class, run.failure);
                assertNotNull(failure.getSQLState(),
                    "expected the abort failure to carry an SQLState");
                cancelPeerBackend(observer, run);
            } catch (Throwable failure) {
                cleanUpFailedRun(observer, run, failure);
                throw failure;
            }
        }
    }

    @Test
    void abortOnClosedConnection(TestDatabase db) throws SQLException {
        Connection connection = db.connect();
        connection.close();
        assertDoesNotThrow(() -> connection.abort(Runnable::run));
    }

    @Test
    void networkTimeout(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertEquals(0, connection.getNetworkTimeout());
            connection.setNetworkTimeout(Runnable::run, 1500);
            assertEquals(1500, connection.getNetworkTimeout());
            assertPsqlState("22023", () -> connection.setNetworkTimeout(Runnable::run, -1));
            assertEquals(1500, connection.getNetworkTimeout());
        }
    }

    private static Run startRun(TestDatabase db) throws SQLException {
        Connection target = db.connect();
        try {
            Statement statement = target.createStatement();
            try {
                int pid = Integer.parseInt(singleValue(statement, "SELECT pg_backend_pid()"));
                assertTrue(pid > 0, "expected a positive target backend PID");
                statement.execute("SET statement_timeout = '12s'");
                Run run = new Run(target, statement, pid);
                run.worker.start(); // The worker owns both resources from now on.
                return run;
            } catch (Throwable failure) {
                closeOnSetupFailure(statement, failure);
                throw failure;
            }
        } catch (Throwable failure) {
            closeOnSetupFailure(target, failure);
            throw failure;
        }
    }

    private static void awaitActivity(Statement observer, Run run) {
        long remaining = run.witnessDeadline - System.nanoTime();
        assertTrue(remaining > 0, "deadline expired waiting for the abortable sleep");
        Waits.until(Math.max(1, NANOSECONDS.toMillis(remaining)),
            "the abortable sleep to reach PgSleep", () -> {
                assertFalse(Thread.currentThread().isInterrupted(), "activity wait interrupted");
                run.requirePending();
                try {
                    return "1".equals(singleValue(observer, "SELECT count(*)" + run.activity));
                } catch (SQLException failure) {
                    throw new AssertionError("could not observe the abortable sleep", failure);
                }
            });
        assertTrue(System.nanoTime() - run.witnessDeadline < 0,
            "activity was not witnessed before the abort deadline");
    }

    private static void cancelPeerBackend(Statement observer, Run run) {
        try (ResultSet rows = observer.executeQuery(run.cancelSql)) {
            // Zero rows for a vanished backend; the one row's value is deliberately ignored.
            rows.next();
        } catch (SQLException ignored) {
            // The target session is aborted; this cleanup is best effort.
        }
    }

    private static void cleanUpFailedRun(Statement observer, Run run, Throwable primary) {
        boolean interrupted = Thread.interrupted() || primary instanceof InterruptedException;
        try {
            if (run.worker.isAlive() && !run.finished) {
                // Qualify the cancel itself: only the exact owned PID while still in its sleep.
                try (ResultSet rows = observer.executeQuery(run.cancelSql)) {
                    if (rows.next()) assertEquals("1", rows.getString(1), "peer cleanup cancel");
                } catch (Throwable cleanup) {
                    if (cleanup != primary) primary.addSuppressed(cleanup);
                }
            }
            for (;;) {
                try {
                    joinBefore(run.worker, run.cleanupDeadline);
                    break;
                } catch (InterruptedException cleanup) {
                    if (!interrupted) primary.addSuppressed(cleanup);
                    interrupted = true;
                } catch (Throwable cleanup) {
                    primary.addSuppressed(cleanup);
                    break;
                }
            }
            if (run.failure != null && run.failure != primary) primary.addSuppressed(run.failure);
        } finally {
            if (interrupted) Thread.currentThread().interrupt();
        }
    }

    private static void joinBefore(Thread worker, long deadline) throws InterruptedException {
        while (worker.isAlive()) {
            long remaining = deadline - System.nanoTime();
            assertTrue(remaining > 0, "sleep worker did not finish before the deadline");
            NANOSECONDS.timedJoin(worker, remaining);
        }
    }

    private static void closeOnSetupFailure(AutoCloseable resource, Throwable primary) {
        try {
            resource.close();
        } catch (Throwable cleanup) {
            if (cleanup != primary) primary.addSuppressed(cleanup);
        }
    }

    private static String singleValue(Statement statement, String sql) throws SQLException {
        try (ResultSet rows = statement.executeQuery(sql)) {
            assertTrue(rows.next(), "expected one row for " + sql);
            String value = rows.getString(1);
            assertFalse(rows.next(), "expected only one row for " + sql);
            return value;
        }
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }

    private static final class Run implements Runnable {
        private final Connection target;
        private final Statement statement;
        private final String activity;
        private final String cancelSql;
        private final Thread worker;
        private final long witnessDeadline;
        private final long cleanupDeadline;
        private volatile Throwable failure;
        private volatile boolean finished;
        private volatile long finishedAt;

        private Run(Connection target, Statement statement, int pid) {
            this.target = target;
            this.statement = statement;
            activity = " FROM pg_stat_activity WHERE pid = " + pid + " AND state = 'active'"
                + " AND query = '" + SLEEP_SQL + "' AND wait_event = 'PgSleep'";
            cancelSql = "SELECT CASE WHEN pg_cancel_backend(pid) THEN '1' ELSE '0' END"
                + activity;
            worker = new Thread(this, "jdbc-connection-abort");
            worker.setDaemon(true);
            long launch = System.nanoTime();
            // The server's 12-second backstop can never satisfy the live witness.
            witnessDeadline = launch + SECONDS.toNanos(8);
            cleanupDeadline = launch + SECONDS.toNanos(16);
        }

        private void requirePending() {
            if (finished) {
                throw new AssertionError("the sleep returned before the live observation", failure);
            }
        }

        /** Executes and closes the transferred target resources on the worker only. */
        @Override
        public void run() {
            try (target; statement) {
                try {
                    statement.execute(SLEEP_SQL);
                } catch (Throwable thrown) {
                    failure = thrown;
                } finally {
                    finishedAt = System.nanoTime();
                    finished = true;
                }
            } catch (Throwable closeFailure) {
                if (failure == null) failure = closeFailure;
            }
        }
    }
}