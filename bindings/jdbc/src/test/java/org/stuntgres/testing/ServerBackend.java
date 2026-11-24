package org.stuntgres.testing;

import java.io.File;
import java.io.IOException;
import java.io.InterruptedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.nio.file.StandardCopyOption;
import java.nio.file.StandardOpenOption;
import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.Properties;
import java.util.concurrent.TimeUnit;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Owns the foreground server and gives each class one of 64 fresh database engines. */
final class ServerBackend implements Backend {
    private static final long START_NANOS = TimeUnit.SECONDS.toNanos(60);
    private static final long STOP_NANOS = TimeUnit.SECONDS.toNanos(30);
    private static final long ABORT_NANOS = TimeUnit.SECONDS.toNanos(5);
    private static final Pattern STARTED = Pattern.compile(
        "(?m)^\\{\\\"tstamp\\\":\\\"[^\\\"\\r\\n]+\\\",\\\"severity\\\":\\\"INFO\\\","
        + "\\\"message\\\":\\\"server started\\\","
        + "\\\"address\\\":\\\"127\\.0\\.0\\.1:(\\d{1,5})\\\","
        + "\\\"databases\\\":(\\[[^\\r\\n]*\\])\\}\\n");

    private final String binary = Props.require("stuntgres.test.server.binary");
    private final Path workdir = Paths.get(Props.require("stuntgres.test.server.workdir"));
    private final int pool = Integer.parseInt(Props.require("stuntgres.test.server.pool"));
    private final String host = Props.require("stuntgres.test.host");
    private final String user = Props.require("stuntgres.test.user");
    private final String password = Props.require("stuntgres.test.password");
    private final String databases;
    private Process process;
    private Path log;
    private Path complete;
    private boolean observed;
    private boolean ready;
    private final Object ownership = new Object();
    private boolean busy;
    private volatile boolean closed;
    private volatile boolean closeUncertain;
    private volatile boolean terminal;
    private Throwable failure;
    private int generation;
    private int used;
    private int port;

    ServerBackend() throws IOException {
        if (pool != 64 || !"127.0.0.1".equals(host)) {
            throw new IOException("server mode requires the loopback rolling64 contract");
        }
        Files.createFile(workdir.resolve("backend.claim"));
        StringBuilder names = new StringBuilder("[");
        for (int i = 0; i < pool; i++) {
            if (i != 0) {
                names.append(',');
            }
            names.append('"').append(String.format("t%03d", i)).append('"');
        }
        databases = names.append(']').toString();
        Runtime.getRuntime().addShutdownHook(
            new Thread(this::close, "jdbc-server-retirement"));
    }

    // Only claim/publication fields use this monitor; no external work runs inside it.
    private boolean claim() {
        synchronized (ownership) {
            if (busy || closed) {
                return false;
            }
            busy = true;
            return true;
        }
    }

    private void relinquish() {
        synchronized (ownership) {
            busy = false;
        }
    }

    private void reserveLaunch() throws IOException {
        boolean allowed;
        synchronized (ownership) {
            allowed = !closed;
        }
        if (!allowed) {
            throw new InterruptedIOException("server launch cancelled by close");
        }
    }

    private static Throwable merge(Throwable primary, Throwable extra) {
        if (primary == null) {
            return extra;
        }
        if (primary != extra) {
            primary.addSuppressed(extra);
        }
        return primary;
    }

    private void remember(Throwable cause) {
        failure = merge(failure, cause);
        try {
            Files.writeString(workdir.resolve("backend.failed"), failure.toString() + "\n",
                StandardCharsets.UTF_8, StandardOpenOption.CREATE, StandardOpenOption.APPEND);
        } catch (IOException | RuntimeException | Error reporting) {
            failure = merge(failure, reporting);
        }
        // An absent terminal receipt is the fallback even when reporting itself fails.
    }

    private void checkpoint(long deadline) throws IOException {
        if (closed || Thread.currentThread().isInterrupted()) {
            throw new InterruptedIOException("server startup cancelled; capture: " + log);
        }
        if (!process.isAlive()) {
            throw new IOException("server exited before admission; capture: " + log);
        }
        if (System.nanoTime() >= deadline) {
            throw new IOException("server admission timed out; capture: " + log);
        }
    }

    private int awaitReady() throws IOException {
        long deadline = System.nanoTime() + START_NANOS;
        SQLException lastProbe = null;
        for (;;) {
            try {
                checkpoint(deadline);
                String text = Files.readString(log, StandardCharsets.UTF_8);
                Matcher match = STARTED.matcher(text);
                while (match.find()) {
                    if (!databases.equals(match.group(2))) {
                        continue;
                    }
                    int candidate = Integer.parseInt(match.group(1));
                    if (candidate < 1 || candidate > 65535) {
                        throw new IOException("invalid server address; capture: " + log);
                    }
                    checkpoint(deadline);
                    // Reserve four seconds for bounded login, socket/query and close work.
                    if (deadline - System.nanoTime() < TimeUnit.SECONDS.toNanos(4)) {
                        throw new IOException("server admission budget exhausted; capture: " + log);
                    }
                    try {
                        probe(candidate);
                        checkpoint(deadline);
                        return candidate;
                    } catch (SQLException unavailable) {
                        lastProbe = unavailable;
                    }
                }
                checkpoint(deadline);
                Waits.pause(5);
            } catch (IOException startup) {
                if (lastProbe != null) {
                    startup.addSuppressed(lastProbe);
                }
                throw startup;
            }
        }
    }

    private void probe(int candidate) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("user", user);
        properties.setProperty("password", password);
        properties.setProperty("connectTimeout", "1");
        properties.setProperty("loginTimeout", "1");
        properties.setProperty("socketTimeout", "1");
        properties.setProperty("cancelSignalTimeout", "1");
        properties.setProperty("sslmode", "disable");
        properties.setProperty("gssEncMode", "disable");
        String url = "jdbc:postgresql://127.0.0.1:" + candidate + "/t000";
        try (Connection connection = DriverManager.getConnection(url, properties);
                Statement statement = connection.createStatement()) {
            statement.setQueryTimeout(1);
            try (ResultSet result = statement.executeQuery(
                    "SELECT current_database(), current_user")) {
                if (!result.next() || !"t000".equals(result.getString(1))
                        || !user.equals(result.getString(2)) || result.next()) {
                    throw new SQLException("server admission returned unexpected connection facts");
                }
            }
        }
    }

    private void spawn() throws IOException {
        Throwable retirement = retire(null);
        if (retirement != null || process != null || failure != null) {
            throw new IOException("previous server retirement failed; retained " + workdir,
                retirement == null ? failure : retirement);
        }
        generation++;
        log = workdir.resolve("server-" + generation + ".log");
        complete = workdir.resolve("generation-" + generation + ".complete");
        observed = false;
        Files.createFile(log);
        Files.createFile(workdir.resolve("generation-" + generation + ".intent"));
        ProcessBuilder builder = new ProcessBuilder(binary, "serve", "-l", "127.0.0.1:0",
            "-u", workdir.resolve("users").toString(),
            "-p", workdir.resolve("stuntgres-" + generation + ".pidfile").toString());
        builder.environment().remove("STUNTGRES_READY_FD");
        builder.redirectErrorStream(true);
        builder.redirectOutput(ProcessBuilder.Redirect.appendTo(log.toFile()));
        builder.redirectInput(new File("/dev/null"));
        reserveLaunch();
        process = builder.start();
        port = awaitReady();
        used = 0;
        ready = true;
    }

    // Only waitFor returning true establishes completion, never isAlive or a PID file.
    private Throwable awaitCompletion(long deadline, Throwable primary, int[] interrupts) {
        while (!observed && System.nanoTime() < deadline) {
            try {
                long remaining = Math.max(1, deadline - System.nanoTime());
                observed = process.waitFor(remaining, TimeUnit.NANOSECONDS);
            } catch (InterruptedException interrupted) {
                interrupts[0]++;
                if (interrupts[0] > 1) {
                    primary = merge(primary, interrupted);
                }
            } catch (RuntimeException | Error waitFailure) {
                primary = merge(primary, waitFailure);
                break;
            }
        }
        return primary;
    }

    private Throwable retire(Throwable primary) {
        if (process == null) {
            ready = false;
            return primary;
        }
        int[] interrupts = {0};
        try {
            return retire(primary, interrupts);
        } finally {
            if (interrupts[0] != 0) {
                Thread.currentThread().interrupt();
            }
        }
    }

    // One caller owns this history across ownership waiting and actual retirement.
    private Throwable retire(Throwable primary, int[] interrupts) {
        ready = false;
        if (Thread.interrupted()) {
            interrupts[0]++;
        }
        Throwable cleanup = null;
        try {
            if (process != null && !observed) {
                try {
                    process.destroy();
                } catch (RuntimeException | Error termination) {
                    cleanup = merge(cleanup, termination);
                }
                cleanup = awaitCompletion(System.nanoTime() + STOP_NANOS, cleanup, interrupts);
                if (!observed) {
                    cleanup = merge(cleanup,
                        new IOException("server required forced abort: " + log));
                    try {
                        process.destroyForcibly();
                    } catch (RuntimeException | Error abort) {
                        cleanup = merge(cleanup, abort);
                    }
                    cleanup = awaitCompletion(System.nanoTime() + ABORT_NANOS, cleanup, interrupts);
                }
            }
            if (process != null && observed) {
                if (process.exitValue() != 0) {
                    cleanup = merge(cleanup,
                        new IOException("server exited unsuccessfully: " + log));
                }
                // This receipt is permitted only after waitFor confirmed this exact Process.
                if (!Files.exists(complete)) {
                    Files.createFile(complete);
                }
                process = null;
            } else if (process != null) {
                cleanup = merge(cleanup, new IOException("server completion unconfirmed: " + log));
            }
        } catch (IOException | RuntimeException | Error unexpected) {
            cleanup = merge(cleanup, unexpected);
        } finally {
            if (Thread.interrupted()) {
                interrupts[0]++;
            }
            if (interrupts[0] > 1) {
                cleanup = merge(cleanup, new IOException("repeated interruption retiring " + log));
            }
        }
        if (cleanup != null) {
            remember(cleanup);
        }
        return cleanup == null ? primary : merge(primary, cleanup);
    }

    /**
     * Grants the next unused engine; the 65th grant follows completed retirement.
     *
     * @return one database reserved for the calling class
     * @throws IOException if startup, cancellation or ownership retirement fails
     */
    @Override
    public TestDatabase acquire() throws IOException {
        if (!claim()) {
            throw new IOException("server backend is closed or already owned");
        }
        try {
            if (closed || failure != null) {
                throw new IOException("server backend unavailable; retained " + workdir, failure);
            }
            if (Thread.currentThread().isInterrupted()) {
                throw new InterruptedIOException("server acquisition cancelled");
            }
            if (process != null && (!ready || !process.isAlive())) {
                throw new IOException("current server generation died; capture: " + log);
            }
            if (process == null || used == pool) {
                spawn();
            }
            if (closed) {
                throw new InterruptedIOException("server acquisition cancelled by close");
            }
            return new TestDatabase(Mode.SERVER, host, port, String.format("t%03d", used++),
                user, password);
        } catch (IOException | RuntimeException | Error primary) {
            remember(primary);
            retire(primary);
            throw primary;
        } finally {
            relinquish();
        }
    }

    /**
     * Does not reuse a database: its engine belongs to its first class until retirement.
     *
     * @param database the class's completed lease
     */
    @Override
    public void release(TestDatabase database) {
        // Intentionally no pool return or reset.
    }

    /** Permanently revokes launch authority; cleanup failure is retained, never thrown. */
    @Override
    public void close() {
        closed = true;
        int incoming = Thread.interrupted() ? 1 : 0;
        int[] interrupts = null;
        boolean owned = false;
        long deadline = System.nanoTime() + START_NANOS + STOP_NANOS + ABORT_NANOS;
        try {
            interrupts = new int[] {incoming};
            while (!owned) {
                synchronized (ownership) {
                    if (terminal && !busy) {
                        return;
                    }
                    if (!busy) {
                        busy = true;
                        owned = true;
                    } else if (System.nanoTime() >= deadline) {
                        closeUncertain = true;
                        return;
                    }
                }
                if (!owned) {
                    if (Thread.interrupted()) {
                        interrupts[0]++;
                    }
                    Waits.pause(5);
                }
            }
            if (interrupts[0] > 1 || closeUncertain) {
                remember(new IOException("server close ownership wait failed: " + workdir));
            }
            retire(null, interrupts);
            if (process == null && failure == null) {
                Path pending = workdir.resolve("backend.closed.pending");
                Files.writeString(pending, generation + "\n", StandardCharsets.US_ASCII,
                    StandardOpenOption.CREATE_NEW);
                Files.move(pending, workdir.resolve("backend.closed"),
                    StandardCopyOption.ATOMIC_MOVE);
                synchronized (ownership) {
                    terminal = true;
                }
            }
        } catch (Throwable closing) {
            closeUncertain = true;
            synchronized (ownership) {
                terminal = false;
            }
            if (owned) {
                try {
                    remember(closing);
                } catch (Throwable reporting) {
                    // Prearmed intent and absent terminal receipt retain uncertainty.
                }
            }
        } finally {
            int observedInterrupts = interrupts == null ? incoming : interrupts[0];
            if (Thread.interrupted()) {
                observedInterrupts++;
            }
            if (observedInterrupts > 1) {
                closeUncertain = true;
            }
            if (owned) {
                if (closeUncertain) {
                    try {
                        remember(new IOException(
                            "concurrent close remained uncertain: " + workdir));
                    } catch (Throwable reporting) {
                        // The shell-prearmed retiring guard remains authoritative.
                    }
                }
                relinquish();
                if (terminal && !closeUncertain && failure == null) {
                    try {
                        Files.deleteIfExists(workdir.resolve("backend.retiring"));
                    } catch (Throwable reporting) {
                        try {
                            remember(reporting);
                        } catch (Throwable unavailable) {
                            // A retained guard blocks deletion even if reporting fails.
                        }
                    }
                }
            }
            if (observedInterrupts != 0) {
                Thread.currentThread().interrupt();
            }
        }
    }
}
