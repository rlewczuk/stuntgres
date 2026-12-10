package org.stuntgres.pq;

import static java.util.concurrent.TimeUnit.MILLISECONDS;
import static java.util.concurrent.TimeUnit.NANOSECONDS;
import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.pq.LoaderProbe.ConnAction.*;
import static org.stuntgres.pq.LoaderProbe.ConnExit.*;
import static org.stuntgres.pq.LoaderProbe.ConnFault.*;
import static org.stuntgres.pq.LoaderProbe.ConnObject.CONNINFO;
import static org.stuntgres.pq.LoaderProbe.ConnObject.PGCONN;
import static org.stuntgres.pq.LoaderProbe.ConnObject.WRAPPER;
import static org.stuntgres.pq.LoaderProbe.ConnStage.*;

import java.io.IOException;
import java.lang.reflect.InvocationTargetException;
import java.math.BigDecimal;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.stuntgres.pq.LoaderProbe.*;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER})
@Timeout(value = 9800, unit = MILLISECONDS, threadMode = Timeout.ThreadMode.SAME_THREAD)
class ConnBaseTest {
    private static final String CLOSED = "the connection is closed";
    private static final String RESIDUAL = "the native shim failed without an exception";
    private static final String TIMEOUT = "timeout expired";
    private static final String MALFORMED = "this is not a conninfo";
    private static final String PARSE_ERROR =
        "missing \"=\" after \"this\" in connection info string";
    private static final String ADDRESS = "connection to server at \"127.0.0.1\", port ";
    private static final String MISSING = " failed: FATAL:  database \"no_such_db\" does not exist";
    private static final String OWNER_OK = "connection ownership checked\n";
    private static final String QUIET_OK = "quiet startup checked\n";
    private static final String BASE = "stuntgres.test.basedir";
    private static final String BUILD = "stuntgres.test.builddir";
    private static final String SHIM = NativeLoader.TEST_SHIM_PROPERTY;
    private static final String LIBRARY = NativeLoader.TEST_LIBRARY_PROPERTY;
    private static final String PREFIX = NativeLoader.TEST_PREFIX_PROPERTY;

    private static final class Conn extends ConnBase {
        Conn(long handle) { super(handle); }
    }

    @Test
    void connectAndClose(TestDatabase db) throws PqException {
        lifecycle(db.conninfo(), 1, false);
    }

    @Test
    void methodsAfterClose(TestDatabase db) throws PqException {
        lifecycle(db.conninfo(), 0, true);
    }

    @Test
    void unknownDatabase(TestDatabase db) {
        var error = rejected(missingDatabase(db.conninfo(), db.name()), 0);
        assertEquals(9, error.kind());
        assertTrue(error.getMessage().startsWith(ADDRESS), "expected leased server address");
        assertTrue(error.getMessage().endsWith(MISSING), "expected missing database diagnosis");
    }

    @Test
    void malformedConninfo() {
        diagnostic(rejected(MALFORMED, 0), 9, PARSE_ERROR);
    }

    @Test
    void nulInConninfo() {
        diagnostic(rejected("host=a\0b", 0), 6, "the connection string contains a NUL character");
    }

    @Test
    void timeLimit() {
        long start = System.nanoTime();
        var error = rejected("host=10.255.255.1 port=5432 dbname=x user=x", 300);
        long elapsed = System.nanoTime() - start;
        assertEquals(9, error.kind());
        if (elapsed >= MILLISECONDS.toNanos(300)) {
            checkTimeout(elapsed);
            diagnostic(error, 9, TIMEOUT);
        }
    }

    @Test
    void manyConnections(TestDatabase db) throws PqException {
        for (int i = 0; i < 20; i++) {
            healthy(db.conninfo(), 0);
        }
    }

    @Test
    void maximumPollingBudget(TestDatabase db) throws PqException {
        healthy(db.conninfo(), Long.MAX_VALUE);
    }

    @Test
    void quietStartupTimeout(TestDatabase db) throws Exception {
        runProbe(db, "quiet", QUIET_OK);
    }

    private static void healthy(String info, long budget) throws PqException {
        try (var conn = new Conn(ConnBase.open(info, budget))) {
            assertEquals(ConnStatus.OK, conn.status());
        }
    }

    private static void lifecycle(String info, int rounds, boolean checkClosed) throws PqException {
        var conn = new Conn(ConnBase.open(info, 0));
        try {
            assertFalse(conn.isClosed());
            for (int i = 0; i < rounds; i++) {
                assertEquals(ConnStatus.OK, conn.status());
                assertTrue(conn.errorMessage().isEmpty(), "expected empty connection message");
            }
        } finally {
            conn.close();
        }
        assertTrue(conn.isClosed());
        conn.close();
        if (checkClosed) {
            diagnostic(assertThrows(PqException.class, conn::status), 5, CLOSED);
            diagnostic(assertThrows(PqException.class, conn::errorMessage), 5, CLOSED);
        }
    }

    private static String missingDatabase(String info, String name) {
        return info.replace("dbname='" + name + "'", "dbname='no_such_db'");
    }

    private static PqException rejected(String info, long budget) {
        return assertThrows(PqException.class, () -> new Conn(ConnBase.open(info, budget)).close());
    }

    private static void diagnostic(PqException error, int kind, String text) {
        assertEquals(kind, error.kind());
        assertTrue(text.equals(error.getMessage()), "expected diagnostic: " + text);
    }

    private static PqException timedRejection(String info) {
        long start = System.nanoTime();
        var error = rejected(info, 300);
        checkTimeout(System.nanoTime() - start);
        return error;
    }

    private static void checkTimeout(long elapsed) {
        long millis = NANOSECONDS.toMillis(elapsed);
        assertTrue(elapsed >= MILLISECONDS.toNanos(300) && elapsed <= MILLISECONDS.toNanos(5000),
            () -> "polling elapsed " + millis + " ms");
    }

    // The listening socket queues the connection and startup bytes during open().
    // Drain the accepted stream afterward, without sending anything or closing on EOF.
    private static final class QuietPeer implements AutoCloseable {
        private final ServerSocket listener;
        private Socket accepted;

        QuietPeer() throws IOException {
            listener = new ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"));
        }

        String conninfo() {
            return "host=127.0.0.1 hostaddr=127.0.0.1 port=" + listener.getLocalPort()
                + " dbname=x user=x sslmode=disable gssencmode=disable";
        }

        void expectEof() throws IOException {
            long deadline = deadline(1000);
            listener.setSoTimeout(1000);
            accepted = listener.accept();
            var fields = ByteBuffer.wrap(read(8, deadline));
            int length = fields.getInt();
            assertTrue(length > 8 && length <= 10_000, "invalid startup length");
            assertEquals(3 << 16, fields.getInt(), "expected PostgreSQL protocol 3 startup");
            byte[] body = read(length - 8, deadline);
            assertEquals(0, body[body.length - 1], "expected final startup terminator");
            accepted.setSoTimeout(remainingMillis(deadline));
            assertEquals(-1, accepted.getInputStream().read(), "expected client EOF before close");
        }

        private byte[] read(int size, long deadline) throws IOException {
            byte[] bytes = new byte[size];
            for (int offset = 0; offset < size; ) {
                accepted.setSoTimeout(remainingMillis(deadline));
                int length = accepted.getInputStream().read(bytes, offset, size - offset);
                assertTrue(length > 0, "early EOF in startup packet");
                offset += length;
            }
            return bytes;
        }

        /** Closes the peer only after the EOF/receipt checks, or while unwinding a failure. */
        @Override
        public void close() throws IOException {
            try (listener) {
                if (accepted != null) accepted.close();
            }
        }
    }

    /** Current-JDK subprocess entry points for the admitted fixture and actual owner proof. */
    public static final class OwnershipProbe {
        private final String lease;
        private long generation;

        private OwnershipProbe(String lease) {
            this.lease = lease;
        }

        /** Runs the quiet control, fixture launcher, or actual owner without logging inputs. */
        public static void main(String[] args) throws Exception {
            if (args.length == 2 && args[0].equals("launch")) {
                launchOwner(args[1]);
                return;
            }
            Path input = Path.of(args[args.length - 1]);
            List<String> lease = Files.readAllLines(input);
            Files.delete(input);
            NativeLoader.ensureLoaded();
            if (args[0].equals("quiet")) {
                try (var peer = new QuietPeer()) {
                    diagnostic(timedRejection(peer.conninfo()), 9, TIMEOUT);
                    peer.expectEof();
                }
                healthy(lease.get(0), 0);
                System.out.print(QUIET_OK);
                return;
            }
            new OwnershipProbe(lease.get(0)).matrix(lease.get(1), lease.get(2));
            System.out.print(OWNER_OK);
        }

        private void matrix(String db, String port) throws Exception {
            interval(NONE, HEALTHY, lease, null, null);
            for (var fault : List.of(STATUS_SILENT, STATUS_PENDING)) {
                interval(fault, STATUS_FAILED, lease, null, null);
                recover(fault);
            }
            for (var fault : List.of(NONE, ZERO_STATUS_THROW)) {
                interval(fault, ZERO_STATUS, null, CLOSED, null);
                recover(fault);
            }
            badInput(missingDatabase(lease, db), ADDRESS + port + MISSING);
            badInput(MALFORMED, PARSE_ERROR);
            for (var fault : List.of(NONE, TIMEOUT_THROW, TIMEOUT_PENDING)) {
                try (var peer = new QuietPeer()) {
                    interval(fault, NATIVE_TIMEOUT, peer.conninfo(), TIMEOUT, peer);
                }
                recover(fault);
            }
        }

        private void badInput(String input, String message) throws Exception {
            interval(NONE, BAD, input, message, null);
            for (var fault : List.of(MESSAGE_NULL, MESSAGE_PENDING)) {
                interval(fault, MESSAGE_FAILED, input, message, null);
                recover(fault);
            }
        }

        private void recover(ConnFault fault) throws Exception {
            if (fault != NONE) {
                interval(NONE, HEALTHY, lease, null, null);
            }
        }

        private void interval(ConnFault fault, ConnExit exit, String input, String text,
                QuietPeer peer) throws Exception {
            var original = fault.name().endsWith("_PENDING") ? new PqException(8, RESIDUAL) : null;
            ConnReceipt receipt;
            LoaderProbe.beginConnOwnership(fault, original);
            try {
                if (exit == HEALTHY) {
                    lifecycle(input, 2, true);
                } else {
                    var error = switch (exit) {
                        case ZERO_STATUS -> assertThrows(PqException.class, OwnershipProbe::zero);
                        case NATIVE_TIMEOUT -> timedRejection(input);
                        default -> rejected(input, 0);
                    };
                    if (original != null) assertSame(original, error);
                    int kind = fault != NONE ? 8 : exit == ZERO_STATUS ? 5 : 9;
                    diagnostic(error, kind, fault == NONE ? text : RESIDUAL);
                }
            } finally {
                receipt = LoaderProbe.endConnOwnership();
            }
            if (peer != null) peer.expectEof();
            assertEquals(fault, receipt.fault());
            assertTrue(receipt.generation() > generation, "expected a fresh ownership generation");
            generation = receipt.generation();
            LoaderProbe.validateConnOwnership(receipt, exit);
            new Trace(receipt).match(exit, fault, MALFORMED.equals(input));
        }

        private static void zero() throws Throwable {
            var status = ConnBase.class.getDeclaredMethod("status0", long.class);
            status.setAccessible(true);
            try {
                PqLibrary.checkedNonnegative((int) status.invoke(null, 0L));
            } catch (InvocationTargetException wrapper) {
                throw wrapper.getCause();
            }
        }
    }

    private static final class Trace {
        private final ConnReceipt receipt;
        private ConnStage stage;
        private int invocation, index;

        Trace(ConnReceipt receipt) {
            this.receipt = receipt;
        }

        void match(ConnExit exit, ConnFault fault, boolean early) {
            if (exit == ZERO_STATUS) {
                enter(STATUS);
                row(GUARD_NULL, ConnObject.NONE, 0);
                row(RETURN, ConnObject.NONE, fault == ZERO_STATUS_THROW ? -1 : 63);
            } else {
                connect(early, exit == NATIVE_TIMEOUT, fault != TIMEOUT_THROW);
                if (exit != NATIVE_TIMEOUT) handedOff(exit, fault);
            }
            assertEquals(receipt.events().size(), index, "unexpected extra ownership rows");
        }

        private void handedOff(ConnExit exit, ConnFault fault) {
            status(exit == BAD || exit == MESSAGE_FAILED ? 1 : 0, fault);
            if (exit == HEALTHY) {
                for (int i = 0; i < 2; i++) {
                    status(0, NONE);
                    message(1, 0);
                }
            } else if (exit == BAD || exit == MESSAGE_FAILED) {
                message(exit == BAD ? 1 : 0, fault == MESSAGE_PENDING ? 64 : 0);
            }
            enter(FINISH);
            retire();
            row(RETURN, ConnObject.NONE, 0);
        }

        private void connect(boolean early, boolean timeout, boolean pending) {
            enter(CONNECT);
            row(ACQUIRE, CONNINFO, 0);
            row(ACQUIRE, WRAPPER, 0);
            row(CONNECT_INPUT, CONNINFO, 0);
            row(ACQUIRE, PGCONN, 0);
            row(FREE, CONNINFO, 0);
            row(NOTICE_INSTALL, WRAPPER, 0);
            row(PROVIDER_STATUS, PGCONN, early ? 1 : 2);
            if (early) row(EARLY_BAD_SOCKET, PGCONN, -1);
            if (timeout) {
                retire();
                row(REPORT, ConnObject.NONE, 0);
                row(RETURN, ConnObject.NONE, pending ? 64 : 0);
            } else {
                row(RETURN, WRAPPER, 1);
            }
        }

        private void status(int result, ConnFault fault) {
            enter(STATUS);
            if (fault == STATUS_PENDING) {
                row(GUARD_NULL, ConnObject.NONE, 0);
                row(RETURN, ConnObject.NONE, 63);
                return;
            }
            row(GUARD_OK, WRAPPER, 0);
            row(fault == STATUS_SILENT ? GUARD_SILENT : PROVIDER_STATUS,
                fault == STATUS_SILENT ? WRAPPER : PGCONN, result);
            row(RETURN, ConnObject.NONE, fault == STATUS_SILENT ? -1 : result);
        }

        private void message(int copied, int pending) {
            enter(MESSAGE);
            row(GUARD_OK, WRAPPER, 0);
            row(PROVIDER_MESSAGE, PGCONN, 0);
            row(MESSAGE_COPY, WRAPPER, copied);
            row(RETURN, ConnObject.NONE, copied + pending);
        }

        private void retire() {
            row(PQFINISH, PGCONN, 0);
            row(NOTICE_DISCARD, WRAPPER, 0);
            row(FREE, WRAPPER, 0);
        }

        private void enter(ConnStage next) {
            stage = next;
            invocation++;
            row(ENTER, ConnObject.NONE, 0);
        }

        private void row(ConnAction action, ConnObject object, int detail) {
            var expected = new ConnEvent(receipt.generation(), invocation, stage, action,
                object, object.ordinal(), detail);
            assertTrue(index < receipt.events().size(), () -> "missing ownership row " + expected);
            assertEquals(expected, receipt.events().get(index++));
        }
    }

    @Test
    void actualOwnerRetiresConnections(TestDatabase db) throws Exception {
        runProbe(db, "launch", OWNER_OK);
    }

    @Test
    void rejectsExtraLaunchEvidence() throws Exception {
        var run = new RunDirectory();
        try (run) {
            var failure = assertThrows(AssertionError.class, () -> run.execute("synthetic",
                OWNER_OK, List.of("/bin/bash", "-p", "-c", "echo 'connection ownership checked'"
                    + " && echo 'password=synthetic-secret' >&2")));
            assertTrue("synthetic: mismatch byte 29, sample 30".equals(failure.getMessage()),
                "expected bounded synthetic mismatch");
        }
        assertTrue(Files.notExists(run.dir), "synthetic private directory was not removed");
    }

    private static void runProbe(TestDatabase db, String mode, String expected) throws Exception {
        try (var run = new RunDirectory()) {
            Path input = Files.createFile(run.dir.resolve("lease"),
                PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rw-------")));
            Files.write(input, List.of(db.conninfo(), db.name(), Integer.toString(db.port())));
            var command = new ArrayList<>(List.of(javaHome().resolve("bin/java").toString(),
                "-Djava.io.tmpdir=" + run.dir, "-cp", System.getProperty("surefire.test.class.path",
                    System.getProperty("java.class.path"))));
            for (String key : List.of(BASE, BUILD, SHIM, LIBRARY, PREFIX)) {
                command.add("-D" + key + "=" + System.getProperty(key));
            }
            command.addAll(List.of(OwnershipProbe.class.getName(), mode, input.toString()));
            run.execute(mode, expected, command);
        }
    }

    private static void launchOwner(String input) throws IOException {
        var props = Map.of(SHIM, System.getProperty(SHIM), LIBRARY, System.getProperty(LIBRARY),
            PREFIX, System.getProperty(PREFIX));
        var outcome = LoaderProbe.runWithConnOwnershipFixture(OwnershipProbe.class, props,
            ownerSource(), jniHeaders(), input);
        assertEquals(0, outcome.exitCode(), "actual JNI ownership child failed");
        assertTrue(OWNER_OK.equals(outcome.output()), "ownership evidence or JNI output differs");
        System.out.print(OWNER_OK);
    }

    @Test
    void pollInfrastructureFailure() throws Exception {
        try (var run = new RunDirectory()) {
            Path source = Files.writeString(run.dir.resolve("poll-driver.c"), POLL_DRIVER);
            Path binary = run.dir.resolve("poll-driver");
            String cc = System.getenv("CC");
            run.execute("isolated owner link", "", List.of(
                cc == null || cc.isEmpty() ? "cc" : cc,
                "-std=c11", "-D_GNU_SOURCE", "-O2", "-g", "-Wall", "-Wextra", "-Werror",
                "-fPIC", "-fvisibility=hidden",
                "-I" + javaHome().resolve("include"), "-I" + javaHome().resolve("include/linux"),
                "-I" + ownerSource().getParent(), "-I" + jniHeaders(),
                "-Wl,--allow-multiple-definition",
                "-Wl,--wrap=poll,--wrap=__poll_chk,--wrap=free",
                source.toString(), ownerSource().toString(),
                ownerSource().resolveSibling("sjni_util.c").toString(),
                "-o", binary.toString()));
            for (String fault : List.of("EIO", "NVAL")) {
                run.execute(fault, "", List.of(binary.toString(), fault));
            }
        }
    }

    private static Path javaHome() {
        return Path.of(System.getProperty("java.home"));
    }

    private static Path ownerSource() {
        return Path.of(System.getProperty(BASE), "src/main/c/sjni_conn.c");
    }

    private static Path jniHeaders() {
        return Path.of(System.getProperty(BUILD), "jni");
    }

    private static long deadline(long millis) {
        return System.nanoTime() + MILLISECONDS.toNanos(millis);
    }

    private static long remaining(long deadline) {
        return Math.max(0, deadline - System.nanoTime());
    }

    private static int remainingMillis(long deadline) {
        long nanos = remaining(deadline);
        assertTrue(nanos > 0, "quiet peer observation deadline expired");
        return Math.max(1, (int) NANOSECONDS.toMillis(nanos));
    }

    // setsid may fork if already a group leader. The PID gate then fails before any payload.
    private static final String GROUP_GUARD = """
        IFS= read -r owner && [[ $owner == "$$" ]] || exit 125
        trap 'kill -KILL 0' EXIT
        trap 'exit 125' TERM
        exec 3<&0
        (trap - EXIT TERM; read -r -t "$1" -u 3; kill -KILL 0) &
        shift
        "$@" </dev/null 3<&- &
        wait "$!" || exit "$?"
        kill -KILL %1 || exit "$?"; wait %1 2>/dev/null; [[ $? == 137 ]] || exit 125
        trap - EXIT
        """;

    private static final class RunDirectory implements AutoCloseable {
        private final long work = deadline(7500), cleanup = work + MILLISECONDS.toNanos(2000);
        private final Path dir;
        private boolean retired = true;

        RunDirectory() throws IOException {
            dir = Files.createTempDirectory("conn-base-",
                PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------")));
        }

        void execute(String phase, String expected, List<String> argv)
            throws IOException, InterruptedException {
            checkWork();
            String seconds = BigDecimal.valueOf(remaining(work), 9).toPlainString();
            var command = new ArrayList<>(List.of("setsid", "--wait", "/bin/bash", "--noprofile",
                "--norc", "-p", "-c", GROUP_GUARD, "conn-base", seconds));
            command.addAll(argv);
            Path output = dir.resolve(phase.replace(' ', '-') + ".out");
            var builder = new ProcessBuilder(command).redirectErrorStream(true)
                .redirectOutput(output.toFile());
            builder.environment().put("TMPDIR", dir.toString());
            builder.environment().remove("BASH_XTRACEFD");
            builder.environment().remove("TMOUT");
            retired = false;
            Process supervisor = builder.start();
            try (var gate = supervisor.getOutputStream()) {
                checkWork();
                gate.write((supervisor.pid() + "\n").getBytes(StandardCharsets.US_ASCII));
                gate.flush();
                if (!supervisor.waitFor(remaining(work), NANOSECONDS)) {
                    throw new IOException(phase + ": execution deadline expired");
                }
                int exit = supervisor.exitValue();
                if (exit != 0) throw new IOException(phase + " guard exited " + exit);
                retired = true;
                byte[] marker = expected.getBytes(StandardCharsets.US_ASCII), sample;
                try (var capture = Files.newInputStream(output)) {
                    sample = capture.readNBytes(marker.length + 1);
                }
                checkWork();
                int at = Arrays.mismatch(marker, sample);
                if (at >= 0) fail(phase + ": mismatch byte " + at + ", sample " + sample.length);
            } catch (IOException | InterruptedException | RuntimeException | Error failure) {
                if (!retired) abort(supervisor, failure);
                throw failure;
            }
        }

        private void checkWork() throws InterruptedException {
            if (Thread.currentThread().isInterrupted())
                throw new InterruptedException("connection test process interrupted");
            assertTrue(remaining(work) > 0, "test process execution deadline expired");
        }

        private void abort(Process supervisor, Throwable failure) {
            boolean interrupted = Thread.interrupted() || failure instanceof InterruptedException;
            try {
                if (supervisor.isAlive()) supervisor.destroy();
                while (supervisor.isAlive()) {
                    long left = remaining(cleanup);
                    if (left == 0) {
                        failure.addSuppressed(new IOException("direct guard retirement not seen"));
                        break;
                    }
                    try {
                        supervisor.waitFor(left, NANOSECONDS);
                    } catch (InterruptedException e) {
                        interrupted = true;
                    }
                }
                // A reaped guard does not attest group-wide retirement on abort.
            } catch (RuntimeException cleanupFailure) {
                failure.addSuppressed(cleanupFailure);
            } finally {
                if (interrupted) Thread.currentThread().interrupt();
            }
        }

        /** Removes private files only when the owned commands completed normally. */
        @Override
        public void close() throws IOException {
            if (!retired) throw new IOException("unconfirmed retirement; private files at " + dir);
            LoaderProbe.deleteTree(dir);
        }
    }

    private static final String POLL_DRIVER = """
        #undef NDEBUG
        #include <assert.h>
        #include <errno.h>
        #include <poll.h>
        #include <stdarg.h>
        #include <stdint.h>
        #include <stdio.h>
        #include <stdlib.h>
        #include <string.h>
        #include "sjni.h"
        #include "org_stuntgres_pq_ConnBase.h"

        enum phase { WAIT, FINISH, DISCARD, WRAPPER_FREE, REPORT, DONE };
        static enum phase next = WAIT;
        static int invalid_descriptor;
        static uintptr_t wrapper;
        struct sjni_pg_conn { int fd; };
        static sjni_pgconn pg = {37};

        static void step(enum phase expected) {
            assert(next == expected);
            ++next;
        }

        static sjni_pgconn *start(const char *value) {
            assert(value && strcmp(value, "host=component") == 0);
            return &pg;
        }

        static int status(const sjni_pgconn *conn) {
            assert(conn == &pg);
            return 2; /* CONNECTION_STARTED */
        }

        static int descriptor(const sjni_pgconn *conn) {
            assert(conn == &pg);
            return conn->fd;
        }

        static int advance(sjni_pgconn *conn) {
            (void) conn;
            abort(); /* Neither wait result permits a poll advance. */
        }

        static void finish(sjni_pgconn *conn) {
            step(FINISH);
            assert(conn == &pg);
        }

        struct sjni_api sjni_pq = {
            .connectStart = start, .status = status, .socket = descriptor,
            .connectPoll = advance, .finish = finish
        };

        int __wrap_poll(struct pollfd *fds, nfds_t count, int timeout) {
            step(WAIT);
            assert(count == 1 && fds->fd == pg.fd && fds->events == POLLOUT);
            assert(fds->revents == 0 && timeout == -1);
            if (invalid_descriptor) {
                fds->revents = POLLNVAL | POLLOUT;
                return 1;
            }
            errno = EIO;
            return -1;
        }

        int __wrap___poll_chk(struct pollfd *fds, nfds_t count, int timeout, size_t length) {
            assert(length >= sizeof *fds);
            return __wrap_poll(fds, count, timeout);
        }

        int sjni_require_loaded(JNIEnv *env) {
            return env == NULL;
        }

        char *sjni_dup_bytes(JNIEnv *env, jbyteArray bytes, jsize *len) {
            assert(!env && !bytes && !len);
            return strdup("host=component");
        }

        void *sjni_alloc(JNIEnv *env, size_t size) {
            assert(!env && size == sizeof(sjni_conn) && !wrapper);
            void *ptr = malloc(size);
            assert(ptr);
            wrapper = (uintptr_t) ptr;
            return ptr;
        }

        void __real_free(void *ptr);
        void __wrap_free(void *ptr) {
            if ((uintptr_t) ptr == wrapper) {
                step(WRAPPER_FREE);
            }
            __real_free(ptr);
        }

        void sjni_notice_install(sjni_conn *conn) {
            assert(conn && (uintptr_t) conn == wrapper && conn->pg == &pg);
        }

        void sjni_notice_discard(sjni_conn *conn) {
            step(DISCARD);
            assert(conn && (uintptr_t) conn == wrapper && conn->pg == &pg);
        }

        void sjni_throw(JNIEnv *env, int kind, const char *format, ...) {
            step(REPORT);
            assert(!env && kind == 9);
            const char expected[] = "connection poll failed";
            char text[sizeof expected];
            va_list args;
            va_start(args, format);
            int n = vsnprintf(text, sizeof text, format, args);
            va_end(args);
            assert(n == (int) sizeof expected - 1 && strcmp(text, expected) == 0);
        }

        sjni_conn *sjni_conn_of(JNIEnv *env, jlong handle) {
            (void) env;
            (void) handle;
            abort();
        }

        jbyteArray sjni_new_bytes(JNIEnv *env, const char *data, size_t len) {
            (void) env;
            (void) data;
            (void) len;
            abort();
        }

        int main(int argc, char **argv) {
            assert(argc == 2);
            invalid_descriptor = strcmp(argv[1], "NVAL") == 0;
            assert(invalid_descriptor || strcmp(argv[1], "EIO") == 0);
            jlong raw = Java_org_stuntgres_pq_ConnBase_connect0(NULL, NULL, NULL, 0);
            assert(raw == 0 && next == DONE);
            return 0;
        }
        """;
}
