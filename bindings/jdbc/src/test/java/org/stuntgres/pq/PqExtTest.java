package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static java.nio.file.LinkOption.NOFOLLOW_LINKS;
import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.pq.ExtFaultFixture.Action.*;
import static org.stuntgres.pq.ExtFaultFixture.Scenario.*;

import java.nio.file.*;
import java.util.*;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.pq.ExtFaultFixture.*;
import org.stuntgres.testing.*;

@DatabaseTest
class PqExtTest {
    private static final String UNSUPPORTED = "the loaded library does not provide PQX";
    private static final String CLOSED = "the connection is closed";
    private static final String RESTORE_ERROR = "restoring the database failed: ";
    private static final String RESIDUAL = "the native shim failed without an exception";
    private static final byte[] EMPTY = new byte[0];
    @Test @Modes({Mode.ORACLE, Mode.SERVER})
    void withoutTheExtensions(TestDatabase db) throws Exception {
        try (var conn = PqConnection.connect(db.conninfo())) {
            fails(10, UNSUPPORTED + "reset", () -> PqExt.reset(conn));
            fails(10, UNSUPPORTED + "dump", () -> PqExt.dump(conn));
            fails(10, UNSUPPORTED + "restore", () -> PqExt.restore(conn, EMPTY));
            fails(10, UNSUPPORTED + "restore", () -> PqExt.restore(conn, null));
        }
    }
    @Test @Modes(Mode.NATIVE)
    void resetRemovesData(TestDatabase db) throws Exception {
        try (var conn = PqConnection.connect(db.conninfo())) {
            seed(conn, "ext_reset", "(1)");
            PqExt.reset(conn);
            missing(conn, "ext_reset");
            rows(conn.exec("SELECT 17"), "17");
        }
    }
    @Test @Modes(Mode.NATIVE)
    void dumpAndRestore(TestDatabase db) throws Exception {
        try (var conn = PqConnection.connect(db.conninfo())) {
            seed(conn, "d", "(1), (2)");
            byte[] dump = PqExt.dump(conn);
            assertTrue(dump != null && dump.length > 0);
            fails(6, "the dump is null", () -> PqExt.restore(conn, null));
            rows(conn.exec("SELECT sum(a) FROM d"), "3");
            command(conn, "DROP TABLE d");
            PqExt.restore(conn, dump);
            rows(conn.exec("SELECT sum(a) FROM d"), "3");
        }
        var child = ExtFaultFixture.run(Probe.class, db);
        assertEquals(0, child.exitCode(), child::output);
        checkDiagnostics(child.output());
        Files.writeString(Path.of(System.getProperty("stuntgres.test.builddir"),
            "pq-ext-jni-diagnostics.txt"), child.output(), UTF_8);
    }
    @Test @Modes(Mode.NATIVE)
    void restoreOfGarbageFails(TestDatabase db) throws Exception {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqException failure = assertThrows(PqException.class,
                () -> PqExt.restore(conn, "not a dump".getBytes(UTF_8)));
            assertEquals(8, failure.kind());
            assertTrue(failure.getMessage().startsWith(RESTORE_ERROR), failure::getMessage);
            rows(conn.exec("SELECT 17"), "17");
        }
    }
    @Test @Modes(Mode.NATIVE)
    void closedConnection(TestDatabase db) throws Exception {
        var conn = PqConnection.connect(db.conninfo());
        conn.close();
        fails(5, CLOSED, () -> PqExt.reset(conn));
        fails(5, CLOSED, () -> PqExt.dump(conn));
        fails(5, CLOSED, () -> PqExt.restore(conn, EMPTY));
        fails(5, CLOSED, () -> PqExt.restore(conn, null));
    }
    private static void fails(int kind, String message, Executable op) {
        checkFailure(kind, message, assertThrows(PqException.class, op));
    }
    private static void checkFailure(int kind, String message, PqException failure) {
        assertEquals(kind, failure.kind());
        assertEquals(message, failure.getMessage());
    }
    private static void seed(ConnExec conn, String table, String values) throws PqException {
        command(conn, "CREATE TABLE " + table + " (a int4)");
        command(conn, "INSERT INTO " + table + "(a) VALUES " + values);
    }
    private static void command(ConnExec conn, String sql) throws PqException {
        assertEquals(ExecStatus.COMMAND_OK, conn.exec(sql).status(), sql);
    }
    private static void missing(ConnExec conn, String table) throws PqException {
        rows(conn.exec("SELECT count(*) FROM pg_class WHERE relname = '" + table + "'"), "0");
    }
    private static void rows(PqResult result, String... expected) {
        assertEquals(ExecStatus.TUPLES_OK, result.status());
        assertEquals(1, result.columnCount());
        assertEquals(expected.length, result.rowCount());
        for (int row = 0; row < expected.length; row++)
            assertEquals(expected[row], result.isNull(row, 0) ? null : result.string(row, 0));
    }

    /** Runs the checked EXT calls in one bounded Native Harness fault child. */
    public static final class Probe {
        private final PqConnection conn;
        private long generation;
        private int dumpLength;
        private Probe(PqConnection conn) { this.conn = conn; }
        /** Consumes the one-shot lease and proves that both child clusters are retired. */
        public static void main(String[] args) throws Throwable {
            assertEquals(1, args.length);
            Path path = Path.of(args[0]);
            Lease lease = ExtFaultFixture.readLease(path);
            assertTrue(Files.notExists(path, NOFOLLOW_LINKS));
            NativeLoader.ensureLoaded();
            assertEquals("SPQ", PqLibrary.prefix());
            String provider = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
            assertTrue(provider != null && Path.of(provider).isAbsolute());
            assertEquals(provider, PqLibrary.path());
            for (int f : new int[] {Feature.EXT_RESET, Feature.EXT_DUMP,
                    Feature.EXT_RESTORE, Feature.EXT_CLUSTER_DROP}) PqLibrary.require(f);
            try (var cluster = new ChildCluster(lease); var conn = cluster.connect()) {
                new Probe(conn).prove();
                seed(conn, "ext_marker", "(41)");
                rows(conn.exec("SELECT a FROM ext_marker"), "41");
            }
            try (var cluster = new ChildCluster(lease); var conn = cluster.connect()) {
                missing(conn, "ext_marker");
            }
        }
        private void prove() throws Throwable {
            assertArrayEquals(EMPTY, invoke(DUMP_EMPTY, null));
            seed(conn, "d", "(1), (2)");
            rows(conn.exec("SELECT a FROM d ORDER BY a"), "1", "2");
            byte[] dump = invoke(DUMP_OK, null);
            assertTrue(dump.length > 0);
            conn.sendQuery("SELECT 1");
            invoke(DUMP_REFUSED, null, null, 8, "dumping the database failed: "
                + "cannot reset, dump or restore the database while a command is in progress");
            rows(conn.getResult(), "1");
            assertNull(conn.getResult());
            invoke(DUMP_NEW_NULL, null, null, 8, RESIDUAL);
            rows(conn.exec("SELECT 17"), "17");
            pending(DUMP_STORE_PENDING, null, "dump");
            rows(conn.exec("SELECT 17"), "17");

            command(conn, "DROP TABLE d");
            seed(conn, "ext_marker", "(41)");
            invoke(RESTORE_OK, dump);
            rows(conn.exec("SELECT a FROM d ORDER BY a"), "1", "2");
            rows(conn.exec("SELECT sum(a) FROM d"), "3");
            missing(conn, "ext_marker");
            command(conn, "INSERT INTO d(a) VALUES (9)");
            seed(conn, "ext_marker", "(41)");
            byte[] binary = Arrays.copyOf(dump, dump.length + 2); // Trailing NUL then FF.
            binary[binary.length - 1] = (byte) 0xff;
            for (Scenario s : List.of(RESTORE_REFUSED, RESTORE_REGION_PENDING, RESTORE_OOM,
                    RESTORE_REPORT_NULL)) {
                switch (s) {
                    case RESTORE_REFUSED ->
                        invoke(s, binary, null, 8, RESTORE_ERROR + "ERROR:  NUL in SQL");
                    case RESTORE_REGION_PENDING -> pending(s, binary, "restore");
                    case RESTORE_OOM -> invoke(s, binary, null, 4,
                        "out of memory in the native shim (" + (binary.length + 1) + " bytes)");
                    case RESTORE_REPORT_NULL -> invoke(s, binary, null, 8, RESIDUAL);
                    default -> throw new AssertionError(s);
                }
                rows(conn.exec("SELECT a FROM ext_marker"), "41");
                rows(conn.exec("SELECT sum(a) FROM d"), "12");
                rows(conn.exec("SELECT 17"), "17");
            }
            invoke(RESTORE_EMPTY, EMPTY);
            missing(conn, "d");
            missing(conn, "ext_marker");
            seed(conn, "d", "(5)");
            command(conn, "BEGIN");
            invoke(RESET_REFUSED, null, null, 8, "resetting the database failed: "
                + "cannot reset or restore the database inside a transaction block");
            command(conn, "ROLLBACK");
            rows(conn.exec("SELECT a FROM d"), "5");
            pending(RESET_ENTRY, null, "reset");
            rows(conn.exec("SELECT a FROM d"), "5");
            rows(conn.exec("SELECT 17"), "17");
            invoke(RESET_OK, null);
            missing(conn, "d");
            rows(conn.exec("SELECT 17"), "17");
            assertEquals(14L, generation);
        }
        private void pending(Scenario scenario, byte[] input, String operation) throws Throwable {
            var original = new PqException(8, "prebuilt EXT " + operation + " pending");
            invoke(scenario, input, original, 8, null);
        }
        private byte[] invoke(Scenario scenario, byte[] input) throws Throwable {
            return invoke(scenario, input, null, 0, null);
        }
        private byte[] invoke(Scenario scenario, byte[] input, PqException original,
                int kind, String message) throws Throwable {
            byte[] result = null;
            Throwable failure = null;
            Receipt receipt;
            ExtFaultFixture.begin(scenario, conn, input, original);
            try {
                switch (scenario) {
                    case RESET_OK, RESET_REFUSED, RESET_ENTRY -> PqExt.reset(conn);
                    case DUMP_EMPTY, DUMP_OK, DUMP_REFUSED, DUMP_NEW_NULL, DUMP_STORE_PENDING ->
                        result = PqExt.dump(conn);
                    default -> PqExt.restore(conn, input);
                }
            } catch (Throwable error) {
                failure = error;
            } finally {
                try {
                    receipt = ExtFaultFixture.end();
                } catch (Throwable cleanup) {
                    if (failure == null || failure == cleanup) throw cleanup;
                    failure.addSuppressed(cleanup);
                    throw failure;
                }
            }
            if (kind == 0 && failure != null) throw failure;
            int length = switch (scenario) {
                case DUMP_OK -> dumpLength = assertInstanceOf(byte[].class, result).length;
                case DUMP_NEW_NULL, DUMP_STORE_PENDING -> dumpLength;
                default -> 0;
            };
            new ReceiptCheck(receipt, scenario, generation, length, input).verify();
            generation = receipt.generation();
            if (original != null) assertSame(original, failure);
            else if (kind != 0)
                checkFailure(kind, message, assertInstanceOf(PqException.class, failure));
            return result;
        }
    }

    private record ChildCluster(Lease lease) implements AutoCloseable {
        PqConnection connect() throws PqException { return PqConnection.connect(lease.conninfo()); }
        /** Drops the cluster after the owning connection closes, even on a failed assertion. */
        @Override
        public void close() throws PqException { PqCluster.drop(lease.host(), lease.port()); }
    }
    private record ReceiptCheck(Receipt receipt, Scenario scenario, long previous, int length,
                                byte[] input) {
        void verify() {
            ExtFaultFixture.validate(receipt, scenario, previous, length, input);
            switch (scenario) {
                case DUMP_OK -> {
                    int free = index(DUMP_FREE);
                    Event release = receipt.events().get(free);
                    replace(DUMP_FREE);
                    replace(DUMP_FREE, release, release);
                    replace(DUMP_FREE, new Event(DUMP_FREE, 2, 0, false));
                    var swapped = new ArrayList<>(receipt.events());
                    Collections.swap(swapped, free, index(CONVERT));
                    reject(swapped, receipt.observedInput(), receipt.generation(), 1);
                    reject(receipt.events(), receipt.observedInput(), previous, 1);
                    reject(receipt.events(), receipt.observedInput(), receipt.generation(), 2);
                }
                case DUMP_REFUSED -> {
                    replace(RETURN, new Event(CONVERT, 1, 1, false),
                        new Event(DUMP_FREE, 1, 0, false), new Event(RETURN, 0, 0, false));
                    replace(RETURN, new Event(RETURN, 0, 2, false));
                }
                case DUMP_NEW_NULL -> replace(RETURN, new Event(RETURN, 0, 0, false));
                case DUMP_STORE_PENDING -> {
                    replace(ARRAY_RELEASE);
                    replace(ARRAY_RELEASE, new Event(ARRAY_RELEASE, 2, 0, false));
                }
                case RESTORE_OK -> {
                    replace(OWNER_FREE);
                    replace(INPUT_READY, new Event(INPUT_READY, 1, input.length - 1, false));
                }
                case RESTORE_REFUSED -> {
                    byte[] bytes = receipt.observedInput();
                    bytes[bytes.length - 1] = (byte) 0xfe;
                    reject(receipt.events(), bytes, receipt.generation(), 1);
                }
                case RESTORE_REGION_PENDING -> {
                    replace(HELPER_FREE);
                    replace(RETURN, new Event(RESTORE_PROVIDER, 1, 0, false),
                        new Event(RETURN, 0, -1, true));
                }
                case RESTORE_OOM -> replace(RETURN, new Event(OWNER_FREE, 1, 0, true),
                    new Event(RETURN, 0, -1, true));
                case RESTORE_REPORT_NULL -> replace(REPORT, new Event(REPORT, 0, 1, false));
                case RESET_REFUSED -> replace(RETURN, new Event(RETURN, 0, -1, false));
                case RESET_ENTRY -> replace(RETURN, new Event(RESET_PROVIDER, 0, 1, false),
                    new Event(RETURN, 0, -1, true));
                default -> { } // No mutation selected for these positive controls.
            }
        }
        private int index(Action action) {
            for (int i = 0; i < receipt.events().size(); i++) {
                if (receipt.events().get(i).action() == action) return i;
            }
            throw new AssertionError("missing EXT event for mutation: " + action);
        }
        private void replace(Action action, Event... replacement) {
            var events = new ArrayList<>(receipt.events());
            int i = index(action);
            events.remove(i);
            events.addAll(i, List.of(replacement));
            reject(events, receipt.observedInput(), receipt.generation(), 1);
        }
        private void reject(List<Event> events, byte[] observed, long generation, int invocations) {
            var forged = new Receipt(receipt.scenario(), generation, invocations, events, observed);
            assertThrows(AssertionError.class,
                () -> ExtFaultFixture.validate(forged, scenario, previous, length, input));
        }
    }
    private static void checkDiagnostics(String output) {
        String common = "SEGV|BUS|FPE|ILL|USR2";
        String go = common + "|PIPE|XFSZ";
        String heads = Runtime.version().feature() == 17 ? go : common;
        var warning = Pattern.compile("Warning: (SIG(?:" + heads + ")) handler modified!\\n");
        String flag = "SA_(?:NOCLDSTOP|ONSTACK|RESETHAND|RESTART|SIGINFO|NOCLDWAIT|NODEFER)";
        String fields = "[a-zA-Z0-9_:.]{1,100}(?:\\+\\d{1,10})?"
            + "(?: in [\\w.-]{1,100}(?:\\+\\d{1,10})?)?, mask=[01?]{32}, flags=(?:none|"
            + flag + "(?:\\|" + flag + "){0,6})(?:\\|Unknown_flags:[0-9a-f]{1,8})?";
        String row = " {1,8}(SIG(?:%s)): " + fields + ", (?:un)?blocked\\n";
        String note = "  \\*\\*\\* Handler was modified!\\n  \\*\\*\\* Expected: " + fields + "\\n";
        String plain = row.formatted(go + "|HUP|INT|TERM|QUIT|TRAP");
        var changed = Pattern.compile(row.formatted(go) + note);
        // \\G anchors each whole table to the end of its predecessor.
        var table = Pattern.compile("\\G(?<heads>(?:" + warning + "){1,7})Signal Handlers:\\n"
            + "(?<rows>(?:" + changed + "|" + plain + "){1,12})Consider using jsig library\\.\\n");
        String text = String.join("\n", output.lines().filter(line -> !line.isBlank()).toList());
        if (text.isEmpty()) return;
        var seen = new HashSet<String>();
        int end = 0;
        for (var blocks = table.matcher(text + "\n"); blocks.find(); end = blocks.end()) {
            var modified = changed.matcher(blocks.group("rows"))
                .results().map(m -> m.group(1)).toList();
            assertTrue(warning.matcher(blocks.group("heads")).results().allMatch(m ->
                seen.add(m.group(1)) && modified.contains(m.group(1))), () -> output);
        }
        assertEquals(text.length() + 1, end, () -> output);
    }
}
