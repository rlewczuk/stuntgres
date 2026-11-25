package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.pq.ExitProbe.*;

import java.io.IOException;
import java.lang.ref.Reference;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.FutureTask;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.ChildJvm;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.testing.Waits;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER})
class HandleReleaseTest {
    private record ChildPids(int a, int b, int c) {}

    @Test
    void aForgottenConnectionIsFinished(TestDatabase db) throws PqException {
        try (PqConnection watcher = PqConnection.connect(db.conninfo())) {
            awaitForgottenConnection(db, watcher);
        }
    }

    @Test
    void aCallInProgressKeepsItsConnection(TestDatabase db)
            throws ExecutionException, InterruptedException {
        FutureTask<PqResult> statement = new FutureTask<>(() ->
            PqConnection.connect(db.conninfo()).exec("SELECT pg_sleep(1.5), 'finished'"));
        Thread worker = new Thread(statement, "jdbc-cleaner-statement");
        worker.setDaemon(true);
        worker.start();
        Throwable primary = null;
        try {
            Waits.until(20000, "the statement", () -> {
                assertFalse(Thread.currentThread().isInterrupted(), "statement wait interrupted");
                System.gc();
                return statement.isDone();
            });
            PqResult result = statement.get();
            assertEquals(ExecStatus.TUPLES_OK, result.status(), result::errorMessage);
            assertEquals(1, result.rowCount());
            assertEquals("finished", result.string(0, 1));
        } catch (Throwable failure) {
            primary = failure;
            throw failure;
        } finally {
            joinWorker(worker, primary);
        }
    }

    @Test
    void closeThenCollect(TestDatabase db) throws PqException {
        try (PqConnection watcher = PqConnection.connect(db.conninfo())) {
            closeAndObserve(db, watcher);
            awaitForgottenConnection(db, watcher);
        }
    }

    @Test
    void releaseActionRunsOnce() {
        Object owner = new Object();
        AtomicInteger calls = new AtomicInteger();
        Runnable release = HandleRelease.register(owner, calls::incrementAndGet);
        try {
            assertEquals(0, calls.get());
            release.run();
            assertEquals(1, calls.get());
            release.run();
            release.run();
            assertEquals(1, calls.get());
        } finally {
            Reference.reachabilityFence(owner);
        }
    }

    @Test
    void jvmExitWithOpenConnections(TestDatabase db) throws IOException, PqException {
        Map<String, String> properties = Map.of(
            NativeLoader.TEST_SHIM_PROPERTY, System.getProperty(NativeLoader.TEST_SHIM_PROPERTY),
            NativeLoader.TEST_LIBRARY_PROPERTY,
                System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY),
            NativeLoader.TEST_PREFIX_PROPERTY,
                System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY));
        try (PqConnection watcher = PqConnection.connect(db.conninfo())) {
            checkExit(db.conninfo(), properties, watcher, "return");
            checkExit(db.conninfo(), properties, watcher, "exit");
        }
    }

    private static void awaitForgottenConnection(TestDatabase db, PqConnection watcher)
            throws PqException {
        String pid = Integer.toString(forgetConnection(db, watcher));
        Waits.until(20000, "the cleaner", () -> {
            assertFalse(Thread.currentThread().isInterrupted(), "cleaner wait interrupted");
            System.gc();
            return "0".equals(alive(watcher, pid));
        });
    }
    private static int forgetConnection(TestDatabase db, PqConnection watcher) throws PqException {
        PqConnection victim = PqConnection.connect(db.conninfo());
        try {
            int pid = backendPid(victim);
            assertEquals("1", alive(watcher, Integer.toString(pid)));
            return pid;
        } catch (Throwable failure) {
            closeAfterFailure(failure, victim);
            throw failure;
        } finally {
            Reference.reachabilityFence(victim);
        }
    }

    private static void closeAndObserve(TestDatabase db, PqConnection watcher) throws PqException {
        PqConnection connection = PqConnection.connect(db.conninfo());
        try {
            String pid = Integer.toString(backendPid(connection));
            assertEquals("1", alive(watcher, pid));
            connection.close();
            connection.close();
            assertTrue(connection.isClosed());
            PqException closed = assertThrows(PqException.class, () -> connection.exec("SELECT 1"));
            assertEquals(PqException.CLOSED, closed.kind());
            assertEquals("the connection is closed", closed.getMessage());
            Waits.until(10000, "the explicitly closed backend to retire",
                () -> "0".equals(alive(watcher, pid)));
        } catch (Throwable failure) {
            closeAfterFailure(failure, connection);
            throw failure;
        } finally {
            Reference.reachabilityFence(connection);
        }
    }

    private static void joinWorker(Thread worker, Throwable primary) throws InterruptedException {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
        InterruptedException interrupted = null;
        try {
            for (long left; worker.isAlive() && (left = deadline - System.nanoTime()) > 0;) {
                try {
                    TimeUnit.NANOSECONDS.timedJoin(worker, left);
                } catch (InterruptedException failure) {
                    interrupted = failure;
                }
            }
            assertFalse(worker.isAlive(), "the statement worker did not retire");
            assertNull(interrupted, "interrupted while joining the statement worker");
        } catch (Throwable cleanup) {
            if (primary == null) { throw cleanup; }
            primary.addSuppressed(cleanup);
        } finally {
            if (interrupted != null || primary instanceof InterruptedException) {
                Thread.currentThread().interrupt();
            }
        }
    }

    private static String alive(PqConnection watcher, String pids) {
        return scalar(watcher, "SELECT count(*) FROM pg_stat_activity WHERE pid IN (" + pids + ")");
    }

    private static void checkExit(String conninfo, Map<String, String> properties,
            PqConnection watcher, String how) throws IOException, PqException {
        int watcherPid = backendPid(watcher);
        ChildPids pids = null;
        Throwable primary = null;
        try {
            ChildJvm.Outcome child = ChildJvm.run(ExitProbe.class, properties, List.of(),
                conninfo, how);
            List<String> lines = child.output().lines().toList();
            pids = parseReceipt(lines.isEmpty() ? "" : lines.get(0), watcherPid);
            assertEquals(0, child.exitCode(), () -> child.output().replace(conninfo, "<conninfo>"));
            assertTrue(lines.subList(1, lines.size()).equals(List.of("ending by " + how, "hook ran")),
                how + " probe did not produce the expected ending and hook lines");
            String idlePids = pids.a() + ", " + pids.b();
            Waits.until(10000, "the idle child backends to retire",
                () -> "0".equals(alive(watcher, idlePids)));
            assertEquals("0", scalar(watcher,
                "SELECT count(*) FROM pg_class WHERE relname = 'left_open'"));
        } catch (Throwable failure) {
            primary = failure;
            throw failure;
        } finally {
            try {
                int pid = pids == null ? recoverSleeper(watcher, watcherPid, how) : pids.c();
                if (pid != 0) { select(watcher, "SELECT pg_terminate_backend(" + pid + ")"); }
            } catch (Throwable cleanup) {
                if (primary == null) { throw cleanup; }
                primary.addSuppressed(cleanup);
            }
        }
    }

    private static ChildPids parseReceipt(String line, int watcherPid) {
        var receipt = Pattern.compile("pids ([1-9][0-9]*) ([1-9][0-9]*) ([1-9][0-9]*)")
            .matcher(line);
        assertTrue(receipt.matches(), "the child did not report three positive PIDs");
        int a = Integer.parseInt(receipt.group(1));
        int b = Integer.parseInt(receipt.group(2));
        int c = Integer.parseInt(receipt.group(3));
        assertTrue(a != b && b != c && a != c && a != watcherPid && b != watcherPid
            && c != watcherPid, "child PIDs must be distinct and exclude the watcher");
        return new ChildPids(a, b, c);
    }

    private static int recoverSleeper(PqConnection watcher, int watcherPid, String how) {
        PqResult candidates = select(watcher, "SELECT pid FROM pg_stat_activity"
            + " WHERE datname = current_database() AND application_name = '"
            + ExitProbe.applicationName(how) + "'");
        if (candidates.rowCount() == 0) { return 0; }
        assertEquals(1, candidates.rowCount(), "ambiguous exit sleeper ownership");
        int pid = Integer.parseInt(candidates.string(0, 0));
        assertTrue(pid > 0 && pid != watcherPid, "invalid exit sleeper PID");
        return pid;
    }
}
