package org.stuntgres.jdbc;

import static java.util.concurrent.TimeUnit.NANOSECONDS;
import static java.util.concurrent.TimeUnit.SECONDS;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLTimeoutException;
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
class StmtCancelTest {
    private static final String SLEEP_SQL = "SELECT pg_sleep(30)";

    @Test
    @Timeout(20)
    void cancelFromAnotherThread(TestDatabase db) throws Throwable {
        runSleep(db, Wakeup.CANCEL);
    }

    @Test
    void cancelWhenIdle(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
            Statement statement = connection.createStatement()) {
            statement.cancel();
            assertEquals("1", singleValue(statement, "SELECT 1"));
        }
    }

    @Test
    @Timeout(20)
    void queryTimeout(TestDatabase db) throws Throwable {
        runSleep(db, Wakeup.TIMEOUT);
    }

    @Test
    void timeoutValues(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
            Statement statement = connection.createStatement()) {
            assertEquals(0, statement.getQueryTimeout());
            statement.setQueryTimeout(7);
            assertEquals(7, statement.getQueryTimeout());
            statement.setQueryTimeout(Integer.MAX_VALUE);
            assertEquals(Integer.MAX_VALUE, statement.getQueryTimeout());
            assertPsqlState("22023", () -> statement.setQueryTimeout(-1));
            assertEquals(Integer.MAX_VALUE, statement.getQueryTimeout());
            statement.setQueryTimeout(0);
            assertEquals(0, statement.getQueryTimeout());
        }
    }

    @Test
    @Timeout(20)
    void interruptDoesNotCancel(TestDatabase db) throws Throwable {
        runSleep(db, Wakeup.INTERRUPT_THEN_CANCEL);
    }

    @Test
    void cancelOnClosedStatement(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            Statement statement = connection.createStatement();
            statement.close();
            statement.cancel();
        }
    }

    private static void runSleep(TestDatabase db, Wakeup wakeup) throws Throwable {
        // A separate autocommit peer takes a fresh activity snapshot on each query.
        try (Connection peer = db.connect(); Statement observer = peer.createStatement()) {
            SleepRun run = startSleep(db, wakeup);
            try {
                awaitActivity(observer, run, "the owned sleep to reach PgSleep");
                if (wakeup == Wakeup.INTERRUPT_THEN_CANCEL) {
                    run.requirePending();
                    run.worker.interrupt();
                    awaitActivity(observer, run,
                        "the owned sleep to remain active after interrupt");
                }
                if (wakeup != Wakeup.TIMEOUT) {
                    run.requirePending();
                    run.statement.cancel();
                }
                joinBefore(run.worker, run.witnessDeadline);
                if (run.failure != null) throw run.failure;
            } catch (Throwable failure) {
                cleanUpFailedRun(observer, run, failure);
                throw failure;
            }
        }
    }

    private static SleepRun startSleep(TestDatabase db, Wakeup wakeup) throws SQLException {
        Connection target = db.connect();
        try {
            Statement statement = target.createStatement();
            try {
                int pid = Integer.parseInt(singleValue(statement, "SELECT pg_backend_pid()"));
                assertTrue(pid > 0, "expected a positive target backend PID");
                statement.execute("SET statement_timeout = '12s'");
                if (wakeup == Wakeup.TIMEOUT) statement.setQueryTimeout(1);
                SleepRun run = new SleepRun(target, statement, pid, wakeup);
                run.worker.start(); // The worker now owns both resources, including on failure.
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

    private static void awaitActivity(Statement observer, SleepRun run, String description) {
        long remaining = run.witnessDeadline - System.nanoTime();
        assertTrue(remaining > 0, "deadline expired waiting for " + description);
        Waits.until(Math.max(1, NANOSECONDS.toMillis(remaining)), description, () -> {
            assertFalse(Thread.currentThread().isInterrupted(), "activity wait interrupted");
            run.requirePending();
            try {
                // The one-second timeout may fire just after this positive snapshot.
                return "1".equals(singleValue(observer, "SELECT count(*)" + run.activity));
            } catch (SQLException failure) {
                throw new AssertionError("could not observe the owned sleep", failure);
            }
        });
        assertTrue(System.nanoTime() - run.witnessDeadline < 0,
            "activity was not witnessed before the cancellation deadline");
    }

    private static void cleanUpFailedRun(Statement observer, SleepRun run, Throwable primary) {
        boolean interrupted = Thread.interrupted() || primary instanceof InterruptedException;
        try {
            if (run.worker.isAlive() && run.outcome == null) {
                // Qualify the cancel itself: only the exact owned PID while still in its sleep.
                String sql = "SELECT CASE WHEN pg_cancel_backend(pid) THEN '1' ELSE '0' END"
                    + run.activity;
                try (ResultSet rows = observer.executeQuery(sql)) {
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

    private static SQLException assertPsqlState(String state, Executable call) {
        SQLException failure = assertSqlState(state, call);
        assertEquals("PSQLException", failure.getClass().getSimpleName());
        return failure;
    }

    private enum Wakeup { CANCEL, TIMEOUT, INTERRUPT_THEN_CANCEL }

    private record SleepOutcome(Throwable failure, boolean interrupted, long finishedAt) {
        private static SleepOutcome execute(Statement statement) {
            try {
                statement.execute(SLEEP_SQL);
                return returned(null);
            } catch (Throwable failure) {
                return returned(failure);
            }
        }

        private static SleepOutcome returned(Throwable failure) {
            return new SleepOutcome(failure, Thread.currentThread().isInterrupted(),
                System.nanoTime());
        }
    }

    private static final class SleepRun implements Runnable {
        private final Connection target;
        private final Statement statement;
        private final Wakeup wakeup;
        private final String activity;
        private final Thread worker;
        private final long witnessDeadline;
        private final long cleanupDeadline;
        private volatile SleepOutcome outcome;
        private volatile Throwable failure;

        private SleepRun(Connection target, Statement statement, int pid, Wakeup wakeup) {
            this.target = target;
            this.statement = statement;
            this.wakeup = wakeup;
            activity = " FROM pg_stat_activity WHERE pid = " + pid + " AND state = 'active'"
                + " AND query = '" + SLEEP_SQL + "' AND wait_event = 'PgSleep'";
            worker = new Thread(this, "jdbc-statement-cancel");
            worker.setDaemon(true);
            long launch = System.nanoTime();
            // The server's 12-second backstop can never satisfy the live witness.
            witnessDeadline = launch + SECONDS.toNanos(8);
            cleanupDeadline = launch + SECONDS.toNanos(16);
        }

        private void requirePending() {
            SleepOutcome returned = outcome;
            if (returned != null) {
                throw new AssertionError("sleep returned before the required live observation",
                    returned.failure());
            }
        }

        /** Executes and closes the transferred target resources on the worker only. */
        @Override
        public void run() {
            try (target; statement) {
                SleepOutcome returned = SleepOutcome.execute(statement);
                outcome = returned;
                if (returned.finishedAt() - witnessDeadline >= 0) {
                    throw new AssertionError("sleep returned after the live cancellation deadline",
                        returned.failure());
                }
                SQLException canceled = assertPsqlState("57014", () -> {
                    if (returned.failure() != null) throw returned.failure();
                });
                assertFalse(canceled instanceof SQLTimeoutException);
                if (wakeup == Wakeup.INTERRUPT_THEN_CANCEL) {
                    assertTrue(returned.interrupted(), "sleep worker lost its interrupt flag");
                } else if (wakeup == Wakeup.TIMEOUT) {
                    assertEquals(1, statement.getQueryTimeout());
                    assertEquals("1", singleValue(statement, "SELECT 1"));
                } else {
                    try (Statement fresh = target.createStatement()) {
                        assertEquals("1", singleValue(fresh, "SELECT 1"));
                    }
                }
            } catch (Throwable thrown) {
                failure = thrown;
            }
        }
    }
}
