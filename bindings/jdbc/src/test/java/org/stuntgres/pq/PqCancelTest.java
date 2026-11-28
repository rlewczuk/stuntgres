package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.pq.PqException.CALL_FAILED;
import static org.stuntgres.pq.PqException.CLOSED;

import java.io.IOException;
import java.lang.ref.Reference;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.pq.CancelFaultFixture.Receipt;
import org.stuntgres.pq.CancelFaultFixture.Scenario;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.testing.Waits;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class PqCancelTest {
    private static final String CANCEL_CLOSED = "the cancel handle is closed";
    private static final String CONNECTION_CLOSED = "the connection is closed";
    private static final String RESIDUAL = "the native shim failed without an exception";

    @Test
    @Modes(Mode.NATIVE)
    void nativeCancelAdmittedQuery(TestDatabase db) throws PqException {
        try (var target = PqConnection.connect(db.conninfo());
                var observer = PqConnection.connect(db.conninfo());
                var cancel = PqCancel.of(target)) {
            int pid = target.backendPid();
            assertTrue(pid > 0);
            String sleepSql = "SELECT pg_sleep(30)";
            target.sendQuery(sleepSql);
            String admissionSql = "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = "
                + pid + " AND state = 'active' AND query = '" + sleepSql
                + "' AND wait_event = 'PgSleep')";
            Waits.until(10_000, "the target query to enter PgSleep", () -> {
                try {
                    PqResult admission = observer.exec(admissionSql);
                    assertNotNull(admission);
                    assertEquals(ExecStatus.TUPLES_OK, admission.status());
                    assertEquals(1, admission.rowCount());
                    assertEquals(1, admission.columnCount());
                    String value = admission.string(0, 0);
                    assertNotNull(value);
                    assertTrue("t".equals(value) || "f".equals(value),
                        () -> "not boolean: " + value);
                    return "t".equals(value);
                } catch (PqException e) {
                    throw new AssertionError("could not observe the target query", e);
                }
            });
            cancel.cancel();
            PqResult result = target.getResult();
            assertNotNull(result);
            assertEquals(ExecStatus.FATAL_ERROR, result.status());
            assertEquals("57014", result.errorField(DiagField.SQLSTATE));
            assertEquals("canceling statement due to user request",
                result.errorField(DiagField.MESSAGE_PRIMARY));
            assertNull(target.getResult());
            assertEquals(TransactionStatus.IDLE, target.transactionStatus());
            assertSingleValue(target.exec("SELECT 'still here'"), "still here");
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void cancelFromASecondThread(TestDatabase db) throws Throwable {
        long startedAt = System.nanoTime();
        var statement = new StatementRun(db);
        PqConnection conn = statement.conn;
        boolean started = false;
        Throwable primary = null;
        try (PqCancel cancel = PqCancel.of(conn)) {
            Thread worker = new Thread(statement::execute, "jdbc-cancel-statement");
            worker.setDaemon(true);
            worker.start();
            started = true;

            PqResult result = cancelAndJoin(cancel, statement, worker);
            assertNotNull(result);
            assertEquals(ExecStatus.FATAL_ERROR, result.status());
            assertEquals("57014", result.errorField(DiagField.SQLSTATE));
            assertEquals("canceling statement due to user request",
                result.errorField(DiagField.MESSAGE_PRIMARY));
            assertSingleValue(conn.exec("SELECT 'still here'"), "still here");
            assertEquals(TransactionStatus.IDLE, conn.transactionStatus());
        } catch (Throwable failure) {
            primary = failure;
            throw failure;
        } finally {
            statement.testDone(started, primary);
        }
        assertTrue(System.nanoTime() - startedAt < TimeUnit.SECONDS.toNanos(10),
            "active cancellation case took at least 10 seconds");
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void cancelWhenIdleDoesNothing(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo()); var cancel = PqCancel.of(conn)) {
            cancel.cancel();
            assertSingleValue(conn.exec("SELECT 2"), "2");
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void closeIsIdempotentAndCancelAfterCloseFails(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqCancel cancel = PqCancel.of(conn);
            try {
                cancel.close();
            } finally {
                cancel.close();
            }
            assertPqFailure(CLOSED, CANCEL_CLOSED, cancel::cancel);
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void handleOutlivesItsConnection(TestDatabase db) throws PqException {
        PqConnection conn = PqConnection.connect(db.conninfo());
        try (var cancel = PqCancel.of(conn)) {
            conn.close();
            cancel.cancel();
        } finally {
            if (!conn.isClosed()) conn.close();
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void ofAClosedConnection(TestDatabase db) throws PqException {
        PqConnection conn = PqConnection.connect(db.conninfo());
        conn.close();
        assertClosedConnection(conn);
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void twoHandlesOfOneConnection(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqCancel first = PqCancel.of(conn);
            try (var second = PqCancel.of(conn)) {
                first.cancel();
                second.cancel();
                first.close();
                second.cancel();
            } finally {
                first.close();
            }
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void cancelOwnership(TestDatabase db) throws IOException {
        LoaderProbe.FailureOutcome outcome = CancelFaultFixture.run(Probe.class, db);
        assertEquals(0, outcome.exitCode(), outcome::output);
        assertEquals("", outcome.output(), "unexpected merged CANCEL child output");
    }

    private record StatementOutcome(PqResult result, Throwable failure) { }

    private static final class StatementRun {
        private final AtomicBoolean oneSideDone = new AtomicBoolean();
        private final AtomicReference<StatementOutcome> outcome = new AtomicReference<>();
        private final PqConnection conn;
        private Throwable testFailure;

        private StatementRun(TestDatabase db) throws PqException {
            conn = PqConnection.connect(db.conninfo());
        }

        private void execute() {
            try {
                outcome.set(new StatementOutcome(conn.exec("SELECT pg_sleep(30)"), null));
            } catch (Throwable failure) {
                outcome.set(new StatementOutcome(null, failure));
            } finally {
                // Only the last side done with the connection may close it.
                if (oneSideDone.getAndSet(true)) closeAfter(conn::close, testFailure);
            }
        }

        private void testDone(boolean started, Throwable primary) {
            testFailure = primary; // Published by the handoff if the worker closes later.
            if (!started || oneSideDone.getAndSet(true)) closeAfter(conn::close, primary);
        }
    }

    private static PqResult cancelAndJoin(PqCancel cancel, StatementRun statement, Thread worker)
            throws Throwable {
        Throwable primary = null;
        try {
            Waits.until(20000, "the cancelled statement", () -> {
                assertFalse(Thread.currentThread().isInterrupted(), "statement wait interrupted");
                if (statement.outcome.get() != null) return true;
                try {
                    cancel.cancel();
                } catch (PqException failure) {
                    throw new AssertionError("cancel dispatch failed", failure);
                }
                return statement.outcome.get() != null;
            });
            StatementOutcome outcome = statement.outcome.get();
            if (outcome.failure() != null) throw outcome.failure();
            return outcome.result();
        } catch (Throwable failure) {
            primary = failure;
            throw failure;
        } finally {
            joinWorker(worker, primary);
        }
    }

    private static void joinWorker(Thread worker, Throwable primary) throws InterruptedException {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
        InterruptedException interrupted = Thread.interrupted()
            ? new InterruptedException("interrupted while joining the statement") : null;
        try {
            for (long left; (left = deadline - System.nanoTime()) > 0;) {
                try {
                    TimeUnit.NANOSECONDS.timedJoin(worker, left);
                    if (!worker.isAlive()) break;
                } catch (InterruptedException failure) {
                    if (interrupted == null) interrupted = failure;
                }
            }
            if (worker.isAlive()) {
                var timeout = new AssertionError("the statement worker did not retire");
                if (interrupted == null) throw timeout;
                interrupted.addSuppressed(timeout);
            }
            if (interrupted != null) throw interrupted;
        } catch (Throwable cleanup) {
            if (primary == null) throw cleanup;
            suppress(primary, cleanup);
        } finally {
            if (interrupted != null) Thread.currentThread().interrupt();
        }
    }

    private static void closeAfter(Runnable close, Throwable primary) {
        try {
            close.run();
        } catch (Throwable cleanup) {
            if (primary == null) throw cleanup;
            suppress(primary, cleanup);
        }
    }

    private static void suppress(Throwable primary, Throwable cleanup) {
        if (primary != cleanup) primary.addSuppressed(cleanup);
    }

    private static void assertSingleValue(PqResult result, String value) {
        assertNotNull(result);
        assertEquals(ExecStatus.TUPLES_OK, result.status());
        assertEquals(1, result.rowCount());
        assertEquals(1, result.columnCount());
        assertEquals(value, result.string(0, 0));
    }

    private static void assertPqFailure(int kind, String message, Executable call) {
        assertPqFailure(kind, message, assertThrows(PqException.class, call));
    }

    private static void assertPqFailure(int kind, String message, PqException failure) {
        assertEquals(kind, failure.kind());
        assertEquals(message, failure.getMessage());
    }

    private static void assertClosedConnection(PqConnection conn) {
        assertPqFailure(CLOSED, CONNECTION_CLOSED, assertGetFails(PqException.class, conn));
    }

    private static <T extends Throwable> T assertGetFails(Class<T> type, PqConnection conn) {
        PqCancel unexpected;
        try {
            unexpected = PqCancel.of(conn);
        } catch (Throwable failure) {
            return assertInstanceOf(type, failure);
        }
        var failure = new AssertionError("PqCancel.of returned instead of throwing");
        if (unexpected != null) closeAfter(unexpected::close, failure);
        throw failure;
    }

    /** Runs the CANCEL ownership proof on the private fixture shim. */
    public static final class Probe {
        private long generation;

        private Probe() { }

        /**
         * Consumes the one-shot lease and runs the proof on this platform thread.
         *
         * @param args the single private lease path
         * @throws IOException if lease or provider admission fails
         * @throws PqException if loading or a required database operation fails
         */
        public static void main(String[] args) throws IOException, PqException {
            assertEquals(1, args.length, "CANCEL child needs one lease path");
            Path lease = Path.of(args[0]);
            String conninfo = CancelFaultFixture.readLease(lease);
            assertTrue(Files.notExists(lease), "CANCEL lease was not unlinked before loading");
            NativeLoader.ensureLoaded();
            CancelFaultFixture.requireProvider();
            new Probe().run(conninfo);
        }

        private void run(String conninfo) throws PqException {
            PqConnection conn = PqConnection.connect(conninfo);
            Throwable primary = null;
            try {
                interval(conn, Scenario.IDLE, null);
                interval(conn, Scenario.CLOSED, null);
                for (Scenario fault : List.of(Scenario.DISPATCH_ERROR, Scenario.DISPATCH_NULL,
                        Scenario.DISPATCH_REGION, Scenario.CANCEL_ENTRY, Scenario.GET_REFUSE,
                        Scenario.GET_REFUSE_NULL, Scenario.GET_REFUSE_REGION, Scenario.GET_ENTRY)) {
                    Throwable original = switch (fault) {
                        case DISPATCH_REGION -> new PqException(CALL_FAILED, "original cancel");
                        case CANCEL_ENTRY, GET_REFUSE_REGION, GET_ENTRY ->
                            new IllegalStateException("original " + fault);
                        default -> null;
                    };
                    interval(conn, fault, original);
                    interval(conn, Scenario.IDLE, null);
                    assertSingleValue(conn.exec("SELECT 1"), "1");
                }
                interval(conn, Scenario.POST_CONNECTION_CLOSE, null);
                assertEquals(19L, generation, "final validated CANCEL generation");
            } catch (Throwable failure) {
                primary = failure;
                throw failure;
            } finally {
                if (!conn.isClosed()) closeAfter(conn::close, primary);
            }
        }

        private void interval(PqConnection conn, Scenario scenario, Throwable original)
                throws PqException {
            Throwable primary = null;
            Receipt receipt = null;
            CancelFaultFixture.begin(scenario, conn.handle(), original);
            try {
                switch (scenario) {
                    case GET_REFUSE -> assertPqFailure(CALL_FAILED,
                        "creating the cancel handle failed: no error message",
                        assertGetFails(PqException.class, conn));
                    case GET_REFUSE_NULL -> assertPqFailure(CALL_FAILED, RESIDUAL,
                        assertGetFails(PqException.class, conn));
                    case GET_REFUSE_REGION, GET_ENTRY ->
                        assertSame(original, assertGetFails(original.getClass(), conn));
                    default -> exerciseHandle(conn, scenario, original);
                }
            } catch (Throwable failure) {
                primary = failure;
                throw failure;
            } finally {
                try {
                    receipt = CancelFaultFixture.end();
                } catch (Throwable cleanup) {
                    if (primary == null) throw cleanup;
                    suppress(primary, cleanup);
                } finally {
                    Reference.reachabilityFence(conn);
                }
            }
            CancelFaultFixture.validate(receipt, scenario, generation);
            generation = receipt.generation();
        }

        private static void exerciseHandle(PqConnection conn, Scenario scenario, Throwable original)
                throws PqException {
            PqCancel cancel = PqCancel.of(conn);
            Throwable primary = null;
            try {
                switch (scenario) {
                    case POST_CONNECTION_CLOSE -> conn.close();
                    case DISPATCH_ERROR -> assertPqFailure(CALL_FAILED,
                        "the cancel request failed: fixture cancel dispatch refused",
                        cancel::cancel);
                    case DISPATCH_NULL -> assertPqFailure(CALL_FAILED, RESIDUAL, cancel::cancel);
                    case DISPATCH_REGION, CANCEL_ENTRY ->
                        assertSame(original, assertThrows(original.getClass(), cancel::cancel));
                    case IDLE, CLOSED -> { }
                    default -> throw new AssertionError(scenario);
                }
                cancel.cancel();
            } catch (Throwable failure) {
                primary = failure;
                throw failure;
            } finally {
                closeAfter(cancel::close, primary);
            }
            if (scenario == Scenario.IDLE || scenario == Scenario.CLOSED
                    || scenario == Scenario.POST_CONNECTION_CLOSE) cancel.close();
            if (scenario == Scenario.CLOSED) assertPqFailure(CLOSED, CANCEL_CLOSED, cancel::cancel);
            if (scenario == Scenario.POST_CONNECTION_CLOSE) assertClosedConnection(conn);
        }
    }
}
