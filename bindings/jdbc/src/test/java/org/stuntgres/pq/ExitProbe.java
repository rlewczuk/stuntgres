package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.ref.Reference;
import java.util.concurrent.atomic.AtomicReference;
import org.stuntgres.testing.Waits;

/** Exits a child JVM with an open transaction and a blocked statement. */
public final class ExitProbe {
    private static final String SLEEP_SQL = "SELECT pg_sleep(300)";

    private ExitProbe() {
    }

    /** Accepts fixture conninfo and {@code return} or {@code exit}; leaves connections open. */
    public static void main(String[] args) throws PqException {
        if (args.length != 2 || args[0].isBlank()
                || !("return".equals(args[1]) || "exit".equals(args[1]))) {
            throw new IllegalArgumentException("expected conninfo and return or exit");
        }
        String conninfo = args[0];
        String how = args[1];
        PqConnection a = null;
        PqConnection b = null;
        PqConnection c = null;
        try {
            a = PqConnection.connect(conninfo);
            b = PqConnection.connect(conninfo);
            c = PqConnection.connect(conninfo + " "
                + new Conninfo().add("application_name", applicationName(how)));
            int sleeperPid = backendPid(c);
            System.out.println("pids " + backendPid(a) + " " + backendPid(b) + " " + sleeperPid);
            PqResult begun = a.exec("BEGIN");
            assertEquals(ExecStatus.COMMAND_OK, begun.status(), begun::errorMessage);
            PqResult created = a.exec("CREATE TABLE left_open (n int)");
            assertEquals(ExecStatus.COMMAND_OK, created.status(), created::errorMessage);
            AtomicReference<Throwable> workerFailure = new AtomicReference<>();
            PqConnection sleeper = c;
            Thread worker = new Thread(() -> sleep(sleeper, workerFailure), "jdbc-exit-sleeper");
            worker.setDaemon(true);
            worker.start();
            c = null; // The daemon now owns this connection.
            PqConnection transaction = a;
            PqConnection observer = b;
            String activeSql = "SELECT count(*) FROM pg_stat_activity WHERE pid = " + sleeperPid
                + " AND state = 'active' AND query = '" + SLEEP_SQL + "'";
            Waits.until(10000, "the child statement to be active", () -> {
                assertNull(workerFailure.get(), "the exit sleeper returned early");
                boolean active = "1".equals(scalar(observer, activeSql));
                assertNull(workerFailure.get(), "the exit sleeper returned early");
                return active;
            });
            Runtime.getRuntime().addShutdownHook(new Thread(() -> {
                System.out.println("hook ran");
                Reference.reachabilityFence(transaction);
                Reference.reachabilityFence(observer);
            }, "jdbc-exit-hook"));
            assertNull(workerFailure.get(), "the exit sleeper returned early");
            System.out.println("ending by " + how);
        } catch (Throwable failure) {
            closeAfterFailure(failure, c, b, a);
            throw failure;
        }
        if ("exit".equals(how)) {
            System.exit(0);
        }
    }

    private static void sleep(PqConnection connection, AtomicReference<Throwable> failure) {
        try {
            PqResult result = connection.exec(SLEEP_SQL);
            throw new AssertionError("exit sleeper returned with status " + result.status()
                + ": " + result.errorMessage());
        } catch (Throwable unexpected) {
            failure.set(unexpected);
            closeAfterFailure(unexpected, connection);
        }
    }

    static String applicationName(String how) {
        return "jdbc-pq-13-exit-" + how;
    }

    static int backendPid(PqConnection connection) throws PqException {
        int pid = connection.backendPid();
        assertTrue(pid > 0, "expected a positive backend PID");
        return pid;
    }

    static PqResult select(PqConnection connection, String sql) {
        try {
            PqResult result = connection.exec(sql);
            assertEquals(ExecStatus.TUPLES_OK, result.status(), result::errorMessage);
            assertEquals(1, result.columnCount());
            return result;
        } catch (PqException failure) {
            throw new AssertionError("observation query failed: " + sql, failure);
        }
    }

    static String scalar(PqConnection connection, String sql) {
        PqResult result = select(connection, sql);
        assertEquals(1, result.rowCount());
        return result.string(0, 0);
    }

    static void closeAfterFailure(Throwable failure, PqConnection... connections) {
        for (PqConnection connection : connections) {
            if (connection != null) {
                try {
                    connection.close();
                } catch (Throwable cleanup) {
                    failure.addSuppressed(cleanup);
                }
            }
        }
    }
}
