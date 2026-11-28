package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static java.util.concurrent.TimeUnit.MILLISECONDS;
import static java.util.concurrent.TimeUnit.SECONDS;
import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.pq.ExecStatus.COMMAND_OK;
import static org.stuntgres.pq.NotifyFaultFixture.Action.*;
import static org.stuntgres.pq.NotifyFaultFixture.Exit.*;
import static org.stuntgres.pq.NotifyFaultFixture.Flow.*;
import static org.stuntgres.pq.NotifyFaultFixture.Step.*;
import static org.stuntgres.pq.PqException.CLOSED;

import java.io.IOException;
import java.lang.management.ManagementFactory;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Base64;
import java.util.List;
import java.util.Locale;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.FutureTask;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.NotifyFaultFixture.Action;
import org.stuntgres.pq.NotifyFaultFixture.Call;
import org.stuntgres.pq.NotifyFaultFixture.Event;
import org.stuntgres.pq.NotifyFaultFixture.Exit;
import org.stuntgres.pq.NotifyFaultFixture.Fault;
import org.stuntgres.pq.NotifyFaultFixture.Flow;
import org.stuntgres.pq.NotifyFaultFixture.Mask;
import org.stuntgres.pq.NotifyFaultFixture.Poll;
import org.stuntgres.pq.NotifyFaultFixture.Receipt;
import org.stuntgres.pq.NotifyFaultFixture.Step;
import org.stuntgres.pq.NotifyFaultFixture.Want;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnNotifyTest {
    private static final String MODE = "stuntgres.test.mode";
    private static final String CH = "notify_ownership";
    private static final String RESIDUAL = "the native shim failed without an exception";
    private static final String WAIT = "waiting for notifications failed: ";
    private static final String READ = "reading notifications failed: ";
    private static final String ORACLE_EOF = "server closed the connection unexpectedly\n"
        + "\tThis probably means the server terminated abnormally\n"
        + "\tbefore or while processing the request.";
    private static final int MAX = Integer.MAX_VALUE, READY = 1 | 8 | 16;
    private static final String CASES = "zero empty-array empty-array-fresh empty-array-drain "
        + "pair-zero pair-zero-drain pair-positive pair-positive-drain "
        + "pair-negative pair-negative-drain "
        + "pair-array pair-array-absent pair-array-fresh pair-array-drain "
        + "pair-bytes pair-bytes-absent pair-bytes-fresh pair-bytes-drain "
        + "pair-ctor2 pair-ctor2-absent pair-ctor2-fresh pair-ctor2-drain "
        + "entry entry-original entry-fresh entry-drain "
        + "pair-ctor pair-ctor-absent pair-ctor-fresh pair-ctor-drain "
        + "pair-store pair-store-absent pair-store-fresh pair-store-drain "
        + "pair-ctor2-after pair-ctor2-after-absent pair-ctor2-after-fresh pair-ctor2-after-drain "
        + "pair-store2-after pair-store2-after-absent pair-store2-after-fresh "
        + "pair-store2-after-drain reject-count-ok reject-count-entry reject-unused-script "
        + "quiet max-real max-real-drain script-zero script-positive script-positive-drain "
        + "script-negative script-negative-drain long-min long-min-drain fraction capped "
        + "max-controlled max-past-quotient eintr empty-delivery empty-delivery-drain empty-expiry "
        + "late-ready late-ready-drain clock-start clock-elapsed eio nval nval-mix empty-mask "
        + "out-mask in-out err-delivery err-delivery-drain hup-delivery hup-delivery-drain "
        + "combined-delivery combined-delivery-drain eof eof-fresh eof-drain "
        + "eof-report eof-report-fresh eof-report-drain "
        + "eof-report-pending eof-report-pending-fresh eof-report-pending-drain";
    private static final String EVENT = "(I|M|A|F|S|CR|CC|PR|PC|GR|GC|AUX)(:-?[0-9]+){3}";
    private static final String RECEIPT = "(ENTRY|NOW|QUIET|WAKE|EOF|SCRIPT) "
        + "(ARRAY|NULL|PENDING) [012] (?:-|" + EVENT + "(?:," + EVENT + ")*) "
        + "(?:identity|empty(?:/[0-9]+)?|list/[1-9][0-9]*/" + CH + "/[a-z0-9_,.-]+"
        + "|kind8/[A-Za-z0-9_-]+)";
    private static final List<Event> EMPTY = List.of(e(I, 1), e(M));
    private static final List<Event> ONE = List.of(e(I, 1), e(A, 1), e(M), e(F, 1));
    private static final List<Event> PAIR = List.of(e(I, 1), e(A, 1), e(A, 2), e(M),
        e(F, 1), e(F, 2));

    @Test
    @Modes(Mode.NATIVE)
    void nativePeerNotification(TestDatabase db) throws PqException {
        try (var listener = PqConnection.connect(db.conninfo());
                var sender = PqConnection.connect(db.conninfo())) {
            assertEquals(COMMAND_OK, listener.exec("LISTEN ch").status());
            assertEquals(COMMAND_OK, sender.exec("NOTIFY ch, 'from other'").status());
            int senderPid = sender.backendPid();
            assertTrue(senderPid > 0);
            assertNotEquals(listener.backendPid(), senderPid);
            List<PqNotification> notes = listener.notifies(10_000);
            assertEquals(1, notes.size());
            assertNotification(notes.get(0), "from other", senderPid);
            assertTrue(listener.notifies(0).isEmpty());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void ownNotifications(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertEquals(COMMAND_OK, conn.exec("LISTEN ch").status());
            assertEquals(COMMAND_OK, conn.exec("NOTIFY ch, 'p1'; NOTIFY ch").status());
            int pid = conn.backendPid();
            List<PqNotification> notes = conn.notifies(0);
            assertEquals(2, notes.size());
            assertNotification(notes.get(0), "p1", pid);
            assertNotification(notes.get(1), "", pid);
            assertTrue(conn.notifies(0).isEmpty());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void waitTimesOut(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            long start = System.nanoTime();
            List<PqNotification> notes = conn.notifies(200);
            long elapsed = System.nanoTime() - start;
            assertTrue(notes.isEmpty());
            assertTrue(elapsed >= MILLISECONDS.toNanos(200), "wait ended before 200 ms");
            assertTrue(elapsed < SECONDS.toNanos(5), "wait took at least five seconds");
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void notificationFromAnotherSession(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo());
                var other = PqConnection.connect(db.conninfo())) {
            assertEquals(COMMAND_OK, conn.exec("LISTEN ch").status());
            assertEquals(COMMAND_OK, other.exec("NOTIFY ch, 'from other'").status());
            List<PqNotification> notes = conn.notifies(10_000);
            assertEquals(1, notes.size());
            assertNotification(notes.get(0), "from other", other.backendPid());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void waitEndsWhenANotificationArrives(TestDatabase db) throws Exception {
        try (var other = PqConnection.connect(db.conninfo())) {
            var conn = PqConnection.connect(db.conninfo());
            var result = new FutureTask<List<PqNotification>>(() -> {
                try (conn) {
                    return conn.notifies(20_000);
                }
            });
            var worker = new Thread(result, "notification-listener");
            boolean started = false;
            try {
                assertEquals(COMMAND_OK, conn.exec("LISTEN ch").status());
                worker.setDaemon(true);
                worker.start();
                started = true;
                assertEquals(COMMAND_OK, other.exec("NOTIFY ch, 'late'").status());
                worker.join(SECONDS.toMillis(15));
                assertFalse(worker.isAlive(), "notification listener did not finish within 15 s");
                List<PqNotification> notes = result.get();
                assertEquals(1, notes.size());
                assertNotification(notes.get(0), "late", other.backendPid());
            } finally {
                if (started) {
                    // Only the worker closes this connection, even on test failure.
                    if (worker.isAlive()) {
                        worker.join(SECONDS.toMillis(25));
                    }
                } else {
                    conn.close();
                }
            }
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void notListening(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo());
                var other = PqConnection.connect(db.conninfo())) {
            assertEquals(COMMAND_OK, other.exec("NOTIFY nobody, 'x'").status());
            assertTrue(conn.notifies(100).isEmpty());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void closedConnection(TestDatabase db) throws PqException {
        var conn = PqConnection.connect(db.conninfo());
        conn.close();
        var failure = assertThrows(PqException.class, () -> conn.notifies(0));
        assertEquals(CLOSED, failure.kind());
        assertEquals("the connection is closed", failure.getMessage());
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void notifyOwnership(TestDatabase db) throws IOException {
        Path evidence = Path.of(System.getProperty("stuntgres.test.builddir"), "surefire-reports",
            "ConnNotifyTest-ownership-" + db.mode() + ".txt");
        Files.deleteIfExists(evidence);
        LoaderProbe.FailureOutcome child = NotifyFaultFixture.run(Probe.class, db);
        assertEquals(0, child.exitCode(), child::output);
        String output = child.output();
        assertFalse(output.contains(db.conninfo()), "child output exposed the lease");
        String[] lines = output.split("\n", -1), cases = CASES.split(" ");
        assertEquals(cases.length + 5, lines.length, "unexpected merged child output");
        int at = 0;
        String mode = db.mode().name().toLowerCase(Locale.ROOT);
        assertEquals("vm " + Runtime.version().feature() + " " + mode, lines[at++]);
        assertTrue(lines[at++].matches("backend " + Pattern.quote(db.name())
            + (db.mode() == Mode.ORACLE ? " 180006 UTF8 C C" : " [0-9]+")), "wrong backend");
        assertTrue(lines[at++].matches("ordinary [1-9][0-9]* pair redrained"));
        for (int i = 0; i < cases.length; i++) {
            String name = cases[i], prefix = "case " + name + " " + (i + 1) + " ";
            String line = lines[at++];
            assertTrue(line.startsWith(prefix), "missing or unexpected receipt at " + name);
            String result = line.substring(prefix.length());
            if (name.startsWith("reject-")) {
                String verdict = name.equals("reject-unused-script") ? "unused-script"
                    : "count" + (name.equals("reject-count-entry") ? " identity" : "");
                assertEquals("rejected " + verdict, result, "bad rejection: " + name);
            } else {
                assertTrue(result.matches(RECEIPT), "bad case receipt: " + name);
            }
        }
        assertEquals("complete " + cases.length + " closed disarmed", lines[at++]);
        assertEquals("", lines[at]);
        Files.createDirectories(evidence.getParent());
        Files.writeString(evidence, output, UTF_8);
    }

    private static void assertNotification(PqNotification note, String payload, int pid) {
        assertEquals("ch", note.channel());
        assertEquals(payload, note.payload());
        assertEquals(pid, note.backendPid());
    }

    private static String encode(String text) {
        return Base64.getUrlEncoder().withoutPadding().encodeToString(text.getBytes(UTF_8));
    }
    private static Event e(Action a, long x, long y, long z) { return new Event(a, x, y, z); }
    private static Event e(Action action, long x) { return e(action, x, 0, 0); }
    private static Event e(Action action) { return e(action, 0); }

    /** Runs all fixture calls and owns the listeners on the main platform thread. */
    public static final class Probe {
        private final String conninfo, mode;
        private final List<PqConnection> owned = new ArrayList<>();
        private long generation;
        private String stage = "open-lease";
        private Probe(String conninfo, String mode) { this.conninfo = conninfo; this.mode = mode; }
        public static void main(String[] args) {
            Probe probe = null;
            try {
                probe = new Probe(NotifyFaultFixture.openLease(args), System.getProperty(MODE));
                assertTrue(Files.notExists(Path.of(args[0])), "lease not unlinked");
                probe.stage = "backend";
                probe.backend();
                probe.ownership();
                probe.waits();
                probe.eof("eof", Fault.NONE, PENDING);
                probe.eof("eof-report", Fault.REPORT, NULL);
                probe.eof("eof-report-pending", Fault.REPORT_PENDING, PENDING);
                assertTrue(probe.owned.isEmpty());
                LoaderProbe.disarmFault();
                System.out.println("complete " + probe.generation + " closed disarmed");
            } catch (Exception | Error failure) {
                int location = Arrays.stream(failure.getStackTrace())
                    .filter(f -> "ConnNotifyTest.java".equals(f.getFileName()))
                    .mapToInt(StackTraceElement::getLineNumber).findFirst().orElse(0);
                System.out.println("failed " + (probe == null ? "open-lease" : probe.stage) + " "
                    + failure.getClass().getName() + " " + location);
                System.exit(1);
            }
        }
        private void backend() throws PqException {
            assertTrue(ManagementFactory.getRuntimeMXBean().getInputArguments()
                .contains("-Xcheck:jni"), "child runs without -Xcheck:jni");
            System.out.println("vm " + Runtime.version().feature() + " " + mode);
            try (PqConnection conn = PqConnection.connect(conninfo)) {
                if (mode.equals("oracle")) {
                    PqResult row = row(conn.exec("SELECT current_database(), "
                        + "current_setting('server_version_num'), "
                        + "current_setting('server_encoding'), datcollate, datctype "
                        + "FROM pg_database WHERE datname = current_database()"), 5);
                    assertEquals(List.of("180006", "UTF8", "C", "C"), List.of(row.string(0, 1),
                        row.string(0, 2), row.string(0, 3), row.string(0, 4)));
                    assertEquals(180006, conn.serverVersion());
                    System.out.println("backend " + row.string(0, 0) + " 180006 UTF8 C C");
                } else {
                    assertEquals("server", mode);
                    String name = row(conn.exec("SELECT current_database()"), 1).string(0, 0);
                    System.out.println("backend " + name + " " + conn.serverVersion());
                }
            }
        }
        private PqConnection listen() throws PqException {
            PqConnection conn = PqConnection.connect(conninfo);
            owned.add(conn);
            command(conn, "LISTEN " + CH);
            return conn;
        }
        private void close(PqConnection conn) {
            conn.close();
            assertTrue(owned.remove(conn));
        }
        private void ownership() throws Exception {
            PqConnection conn = listen();
            int pid = pid(conn);
            pair(conn);
            notes(conn.notifies(0), pid, "p1", "");
            notes(conn.notifies(0), pid);
            System.out.println("ordinary " + pid + " pair redrained");
            empty("zero", conn, 0, NOW, new Script());
            var call = call("empty-array", conn, 0, NOW, NULL, 0, Fault.ARRAY, null);
            trace(call, EMPTY);
            report("empty-array", call, failure(call, RESIDUAL));
            fresh("empty-array", conn);
            bufferedPair("pair-zero", conn, 0, NOW);
            bufferedPair("pair-positive", conn, 200, NOW);
            bufferedPair("pair-negative", conn, -1, NOW);
            for (Fault f : List.of(Fault.ARRAY, Fault.BYTES, Fault.CTOR2)) pairFault(conn, f);
            pair(conn);
            var entry = new IllegalStateException("entry object");
            call = call("entry", conn, 0, ENTRY, PENDING, 0, Fault.ENTRY, entry);
            trace(call, List.of());
            report("entry", call, identity(call, entry));
            success("entry-original", conn, 0, NOW, PAIR, pid, "p1", "");
            fresh("entry", conn);
            var faults = List.of(Fault.CTOR, Fault.STORE, Fault.CTOR2_AFTER, Fault.STORE2_AFTER);
            for (Fault fault : faults) pairFault(conn, fault);
            close(conn);
            reject("reject-count-ok", new Want(NOW, ARRAY, 1), Fault.NONE, null, "count");
            reject("reject-count-entry", new Want(ENTRY, PENDING, 1), Fault.ENTRY, entry, "count");
            reject("reject-unused-script", new Want(SCRIPT, ARRAY, 0), Fault.NONE, null,
                "unused script", clock(7, 0));
        }
        private void pairFault(PqConnection conn, Fault fault) throws PqException {
            String label = "pair-" + fault.name().toLowerCase(Locale.ROOT).replace('_', '-');
            boolean silent = fault == Fault.ARRAY || fault == Fault.BYTES || fault == Fault.CTOR2;
            Throwable original = silent ? null : new IllegalStateException(label + " object");
            pair(conn);
            Call call = call(label, conn, 0, NOW, silent ? NULL : PENDING, 2, fault, original);
            trace(call, PAIR);
            report(label, call, silent ? failure(call, RESIDUAL) : identity(call, original));
            empty(label + "-absent", conn, 0, NOW, new Script());
            fresh(label, conn);
        }
        private void reject(String name, Want want, Fault fault, Throwable original, String verdict,
                Step... steps) throws PqException {
            PqConnection conn = listen();
            stage = name;
            generation++;
            var thrown = assertThrowsExactly(IllegalStateException.class,
                () -> NotifyFaultFixture.invoke(conn, 0, want, fault, original, steps));
            assertEquals("notify fixture rejected: " + verdict, thrown.getMessage());
            if (original != null) {
                assertTrue(thrown.getCause() == original || List.of(thrown.getSuppressed())
                    .stream().anyMatch(item -> item == original));
            }
            close(conn);
            System.out.println("case " + name + " " + generation + " rejected "
                + verdict.replace(' ', '-') + (original == null ? "" : " identity"));
        }
        private void waits() throws Exception {
            PqConnection conn = listen();
            long start = System.nanoTime();
            Call quiet = call("quiet", conn, 200, QUIET, ARRAY, 0, Fault.NONE, null);
            long elapsed = System.nanoTime() - start;
            real(quiet, 200, QUIET);
            assertTrue(elapsed >= MILLISECONDS.toNanos(200) && elapsed < SECONDS.toNanos(5));
            report("quiet", quiet, checked(quiet, 0) + "/" + elapsed);
            delivery("max-real", conn, Long.MAX_VALUE, WAKE, new Script());
            empty("script-zero", conn, 0, SCRIPT, new Script());
            bufferedPair("script-positive", conn, 200, SCRIPT);
            bufferedPair("script-negative", conn, -1, SCRIPT);
            delivery("long-min", conn, Long.MIN_VALUE, SCRIPT, new Script().fd()
                .polling(-1, Poll.INTR).polling(-1, Poll.INTR).polling(-1, Poll.IN).empty().fd()
                .gate(-1, Mask.IN, 0));
            empty("fraction", conn, 200, SCRIPT, new Script().tick(0, 100999000)
                .tick(0, 101001000).fd().polling(200, Poll.TIMEOUT).tick(0, 300001000)
                .polling(1, Poll.TIMEOUT).tick(0, 300999000));
            empty("capped", conn, MAX + 9L, SCRIPT, start().fd().polling(MAX, Poll.TIMEOUT)
                .elapsed(MAX).polling(9, Poll.TIMEOUT).elapsed(MAX + 9L));
            long q = Long.MAX_VALUE / 1000;
            empty("max-controlled", conn, Long.MAX_VALUE, SCRIPT,
                start().fd().polling(MAX, Poll.TIMEOUT).elapsed(MAX).polling(MAX, Poll.TIMEOUT)
                .tick(7 + q, 806999999).polling(1, Poll.TIMEOUT).tick(7 + q, 807000000));
            empty("max-past-quotient", conn, Long.MAX_VALUE, SCRIPT,
                new Script().tick(7, 0).tick(8 + q, 0));
            empty("eintr", conn, 200, SCRIPT, start().fd().polling(200, Poll.INTR).elapsed(80)
                .polling(120, Poll.INTR).elapsed(150).polling(50, Poll.INTR).elapsed(200));
            delivery("empty-delivery", conn, 200, SCRIPT, emptyWake().elapsed(80).fd()
                .gate(120, Mask.IN, 0));
            empty("empty-expiry", conn, 200, SCRIPT, emptyWake().elapsed(200));
            delivery("late-ready", conn, 200, SCRIPT, emptyWake().elapsed(80).fd()
                .gate(120, Mask.IN, 201000000));
            waitingFailure("clock-start", conn, new Script().badClock(), "monotonic clock failed");
            waitingFailure("clock-elapsed", conn, start().fd().polling(200, Poll.INTR).badClock(),
                "monotonic clock failed");
            waitingFailure("eio", conn, start().fd().polling(200, Poll.IO), "Input/output error");
            String nval = "poll reported POLLNVAL", unexpected = "unexpected poll events";
            waitingFailure("nval", conn, start().fd().polling(200, Poll.NVAL), nval);
            waitingFailure("nval-mix", conn, start().fd().polling(200, Poll.NVAL_MIX), nval);
            waitingFailure("empty-mask", conn, start().fd().polling(200, Poll.EMPTY), unexpected);
            waitingFailure("out-mask", conn, start().fd().polling(200, Poll.OUT), unexpected);
            waitingFailure("in-out", conn, start().fd().polling(200, Poll.IN_OUT), unexpected);
            delivery("err-delivery", conn, 200, SCRIPT, start().fd().gate(200, Mask.ERR, 0));
            delivery("hup-delivery", conn, 200, SCRIPT, start().fd().gate(200, Mask.HUP, 0));
            delivery("combined-delivery", conn, 200, SCRIPT, start().fd().gate(200, Mask.READY, 0));
            close(conn);
        }
        private static Script start() { return new Script().tick(7, 0).tick(7, 0); }
        private static Script emptyWake() { return start().fd().polling(200, Poll.IN).empty(); }
        private void waitingFailure(String name, PqConnection conn, Script script, String message)
                throws PqException {
            Call call = call(name, conn, 200, SCRIPT, PENDING, 0, Fault.NONE, null, script.wire());
            trace(call, script.events);
            report(name, call, failure(call, WAIT + message));
        }
        private void delivery(String name, PqConnection conn, long millis, Flow flow, Script script)
                throws PqException {
            int victim = pid(conn);
            try (var handoff = new Handoff(generation + 1, victim, name, flow == SCRIPT)) {
                var c = call(name, conn, millis, flow, ARRAY, 1, Fault.NONE, null, script.wire());
                if (flow == WAKE) real(c, millis, flow);
                else trace(c, script.delivery());
                report(name, c, checked(c, handoff.finish(), name));
            }
            empty(name + "-drain", conn, 0, NOW, new Script());
        }
        private void eof(String name, Fault fault, Exit exit) throws PqException {
            PqConnection victim = listen();
            var original = fault == Fault.REPORT_PENDING ? new IllegalStateException(name) : null;
            try (var handoff = new Handoff(generation + 1, pid(victim), null, false)) {
                Call call = call(name, victim, 10000, EOF, exit, 0, fault, original);
                real(call, 10000, EOF);
                String detail;
                if (fault == Fault.NONE) {
                    String provider = victim.errorMessage();
                    assertFalse(provider.isEmpty() || provider.endsWith("\n"));
                    detail = failure(call, READ + provider);
                    if (mode.equals("oracle")) assertEquals(ORACLE_EOF, provider);
                } else {
                    detail = original == null ? failure(call, RESIDUAL) : identity(call, original);
                }
                handoff.finish();
                report(name, call, detail);
            }
            close(victim);
            PqConnection healthy = listen();
            fresh(name, healthy);
            close(healthy);
        }
        private final class Handoff implements AutoCloseable {
            private final FutureTask<Integer> result;
            private final Thread thread;
            private boolean attempted;
            Handoff(long expected, int victim, String payload, boolean acknowledge) {
                result = new FutureTask<>(() -> {
                    try (PqConnection sender = PqConnection.connect(conninfo)) {
                        int senderPid = pid(sender);
                        assertNotEquals(victim, senderPid);
                        NotifyFaultFixture.awaitPoll(expected);
                        if (payload == null) {
                            assertEquals("t", row(sender.exec("SELECT pg_terminate_backend("
                                + victim + ", 5000)"), 1).string(0, 0));
                        } else {
                            send(sender, payload);
                            if (acknowledge) NotifyFaultFixture.sent(expected);
                        }
                        return senderPid;
                    }
                });
                thread = new Thread(result, "notify-owned-controller");
                thread.setDaemon(true);
                thread.start();
            }
            int finish() {
                attempted = true;
                try {
                    thread.join(SECONDS.toMillis(15));
                    assertFalse(thread.isAlive(), "controller completion was not observed");
                    return result.get();
                } catch (InterruptedException failure) {
                    Thread.currentThread().interrupt();
                    throw new AssertionError("controller join interrupted", failure);
                } catch (ExecutionException failure) {
                    throw new AssertionError("controller failed", failure.getCause());
                }
            }
            @Override public void close() { if (!attempted) finish(); }
        }
        private Call call(String name, PqConnection conn, long millis, Flow flow, Exit exit,
                int count, Fault fault, Throwable original, Step... steps) throws PqException {
            stage = name;
            long expected = ++generation;
            Call call = NotifyFaultFixture.invoke(conn, millis, new Want(flow, exit, count),
                fault, original, steps);
            Receipt receipt = call.receipt();
            assertEquals(expected, receipt.generation());
            assertEquals(flow, receipt.flow());
            assertEquals(exit, receipt.exit());
            assertEquals(count, receipt.count());
            return call;
        }
        private void empty(String name, PqConnection conn, long millis, Flow flow, Script script)
                throws PqException {
            Call call = call(name, conn, millis, flow, ARRAY, 0, Fault.NONE, null, script.wire());
            trace(call, script.events);
            report(name, call, checked(call, 0));
        }
        private void success(String name, PqConnection conn, long millis, Flow flow,
                List<Event> expected, int pid, String... payloads) throws PqException {
            Call call = call(name, conn, millis, flow, ARRAY, payloads.length, Fault.NONE, null);
            trace(call, expected);
            report(name, call, checked(call, pid, payloads));
        }
        private void bufferedPair(String name, PqConnection conn, long millis, Flow flow)
                throws PqException {
            pair(conn);
            success(name, conn, millis, flow, PAIR, pid(conn), "p1", "");
            empty(name + "-drain", conn, 0, flow, new Script());
        }
        private void fresh(String name, PqConnection conn) throws PqException {
            String payload = name + "-recovery";
            send(conn, payload);
            success(name + "-fresh", conn, 0, NOW, ONE, pid(conn), payload);
            empty(name + "-drain", conn, 0, NOW, new Script());
        }
    }

    private static final class Script {
        final List<Step> steps = new ArrayList<>();
        final List<Event> events = new ArrayList<>(EMPTY);
        Step[] wire() { return steps.toArray(Step[]::new); }
        Script tick(long sec, long ns) {
            steps.add(clock(sec, ns)); events.add(e(CC, 0, sec, ns)); return this;
        }
        Script elapsed(long ms) { return tick(7 + ms / 1000, ms % 1000 * 1000000); }
        Script badClock() { steps.add(clockFail()); events.add(e(CC, -1)); return this; }
        Script fd() { events.add(e(S)); return this; }
        Script empty() { events.addAll(EMPTY); return this; }
        Script polling(int ms, Poll result) {
            steps.add(poll(ms, result));
            events.add(switch (result) {
                case TIMEOUT -> e(PC, ms, 0, 0);
                case INTR -> e(PC, ms, -1, 4);
                case IO -> e(PC, ms, -1, 5);
                case IN -> e(PC, ms, 1, 1);
                case NVAL -> e(PC, ms, 1, 32);
                case NVAL_MIX -> e(PC, ms, 1, 32 | 1 | 4);
                case EMPTY -> e(PC, ms, 1, 0);
                case OUT -> e(PC, ms, 1, 4);
                case IN_OUT -> e(PC, ms, 1, 1 | 4);
                default -> throw new AssertionError("use gated delivery for ERR/HUP/READY");
            });
            return this;
        }
        Script gate(int ms, Mask mask, long atNanos) {
            steps.add(deliver(ms, mask, atNanos));
            events.add(e(GC, ms, atNanos, 0));
            events.add(e(AUX));
            int bits = switch (mask) {
                case IN -> 1; case ERR -> 8; case HUP -> 16; case READY -> READY;
            };
            events.add(e(PC, ms, 1, bits));
            return this;
        }
        List<Event> delivery() { events.addAll(ONE); return events; }
    }

    private static void trace(Call call, List<Event> expected) {
        List<Event> actual = call.receipt().events();
        assertEquals(expected.size(), actual.size());
        long descriptor = -1;
        for (int i = 0; i < expected.size(); i++) {
            Event want = expected.get(i), got = actual.get(i);
            if (want.action() == S) {
                if (descriptor < 0) descriptor = got.x();
                assertTrue(descriptor >= 0);
                want = e(S, descriptor);
            } else if (want.action() == AUX) {
                assertTrue(eligible(got.z()) && (got.z() & 1) != 0);
                want = e(AUX, 2000, 1, got.z());
            }
            assertEquals(want, got);
        }
    }

    private static void real(Call call, long budget, Flow flow) {
        List<Event> facts = call.receipt().events();
        int at = EMPTY.size();
        assertEquals(EMPTY, facts.subList(0, at));
        Event start = realClock(facts.get(at++)), prev = start;
        long fd = -1;
        boolean newFd = true, polled = false, timedOut = false;
        for (;;) {
            Event now = realClock(facts.get(at++));
            assertTrue(now.y() > prev.y() || (now.y() == prev.y() && now.z() >= prev.z()));
            prev = now;
            long elapsed = (now.y() - start.y()) * 1000
                + Math.floorDiv(now.z() - start.z(), 1000000);
            if (elapsed >= budget) {
                assertTrue(flow == QUIET && timedOut && at == facts.size(), "wrong expiry");
                return;
            }
            if (newFd) {
                Event socket = facts.get(at++);
                if (fd < 0) fd = socket.x();
                assertTrue(fd >= 0);
                assertEquals(e(S, fd), socket);
                newFd = false;
            }
            long ms = Math.min(MAX, budget - elapsed);
            if (!polled && flow != QUIET) {
                if (flow == WAKE) assertEquals(MAX, ms);
                assertEquals(e(GR, ms), facts.get(at++));
            }
            polled = true;
            Event poll = facts.get(at++);
            assertTrue(poll.action() == PR && poll.x() == ms, "wrong owning poll");
            if (poll.y() <= 0) {
                assertTrue(poll.y() == 0 ? poll.z() == 0 : poll.y() == -1 && poll.z() == 4);
                timedOut |= poll.y() == 0;
            } else {
                assertTrue(flow != QUIET && poll.y() == 1 && eligible(poll.z()));
                List<Event> remaining = facts.subList(at, facts.size());
                if (remaining.equals(flow == EOF ? List.of(e(I, 0)) : ONE)) return;
                assertEquals(EMPTY, facts.subList(at, at + EMPTY.size()));
                at += EMPTY.size();
                newFd = true;
            }
        }
    }
    private static Event realClock(Event event) {
        assertTrue(event.action() == CR && event.x() == 0);
        assertTrue(event.y() >= 0 && event.z() >= 0 && event.z() < 1000000000);
        return event;
    }
    private static boolean eligible(long bits) { return bits > 0 && (bits & ~READY) == 0; }
    private static void report(String name, Call call, String checked) {
        Receipt r = call.receipt();
        String facts = String.join(",", r.events().stream()
            .map(e -> e.action() + ":" + e.x() + ":" + e.y() + ":" + e.z()).toList());
        System.out.println("case " + name + " " + r.generation() + " " + r.flow() + " " + r.exit()
            + " " + r.count() + " " + (facts.isEmpty() ? "-" : facts) + " " + checked);
    }
    private static String checked(Call call, int pid, String... payloads) {
        assertNull(call.thrown());
        notes(call.notes(), pid, payloads);
        return payloads.length == 0 ? "empty" : "list/" + pid + "/" + CH + "/"
            + String.join(",", List.of(payloads)).replaceFirst(",$", ",.");
    }
    private static String failure(Call call, String expected) {
        assertNull(call.notes());
        PqException failure = assertInstanceOf(PqException.class, call.thrown());
        assertEquals(PqException.CALL_FAILED, failure.kind());
        assertEquals(expected, failure.getMessage());
        return "kind8/" + encode(failure.getMessage());
    }
    private static String identity(Call call, Throwable original) {
        assertNull(call.notes());
        assertSame(original, call.thrown());
        return "identity";
    }
    private static void notes(List<PqNotification> notes, int pid, String... payloads) {
        assertNotNull(notes);
        assertEquals(payloads.length, notes.size());
        for (int i = 0; i < payloads.length; i++) {
            PqNotification note = notes.get(i);
            assertEquals(CH, note.channel());
            assertEquals(payloads[i], note.payload());
            assertEquals(pid, note.backendPid());
        }
    }
    private static int pid(PqConnection conn) throws PqException {
        int pid = conn.backendPid();
        assertTrue(pid > 0);
        return pid;
    }
    private static PqResult row(PqResult result, int columns) {
        assertTrue(result.status() == ExecStatus.TUPLES_OK
            && result.rowCount() == 1 && result.columnCount() == columns, "expected one row");
        return result;
    }
    private static void command(PqConnection conn, String sql) throws PqException {
        assertEquals(ExecStatus.COMMAND_OK, conn.exec(sql).status());
        assertEquals(TransactionStatus.IDLE, conn.transactionStatus());
    }
    private static void pair(PqConnection conn) throws PqException {
        send(conn, "p1");
        send(conn, "");
    }
    private static void send(PqConnection conn, String payload) throws PqException {
        command(conn, "NOTIFY " + CH + ", '" + payload + "'");
    }
}
