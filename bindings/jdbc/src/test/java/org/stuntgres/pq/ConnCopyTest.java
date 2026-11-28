package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static java.nio.file.LinkOption.NOFOLLOW_LINKS;
import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.pq.CopyFaultFixture.Operation.*;
import static org.stuntgres.pq.ExecStatus.*;
import static org.stuntgres.pq.PqException.*;

import java.io.IOException;
import java.lang.ref.Reference;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.CopyFaultFixture.Action;
import org.stuntgres.pq.CopyFaultFixture.Event;
import org.stuntgres.pq.CopyFaultFixture.Expected;
import org.stuntgres.pq.CopyFaultFixture.Fault;
import org.stuntgres.pq.CopyFaultFixture.Operation;
import org.stuntgres.pq.CopyFaultFixture.Receipt;
import org.stuntgres.pq.CopyFaultFixture.Token;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnCopyTest {
    private static final String COPY_FROM = "COPY t FROM STDIN";
    private static final String TWO_ROWS = "10\tten\n11\t\\N\n";
    private static final String ABORT_TEXT = "stop it";
    private static final String RESIDUAL = "the native shim failed without an exception";

    @Test
    @Modes(Mode.NATIVE)
    void nativeCopyRoundTrip(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            createTable(conn);
            assertStart(conn, COPY_FROM, COPY_IN);
            byte[] rows = utf8(TWO_ROWS);
            conn.putCopyData(rows, 0, rows.length);
            conn.putCopyEnd(null);
            assertCopyDone(conn, "2");
            assertEquals(TransactionStatus.IDLE, conn.transactionStatus());

            assertStart(conn, "COPY (SELECT x, y FROM t ORDER BY x) TO STDOUT", COPY_OUT);
            assertArrayEquals(utf8("10\tten\n"), conn.getCopyData());
            assertArrayEquals(utf8("11\t\\N\n"), conn.getCopyData());
            assertNull(conn.getCopyData());
            assertCopyDone(conn, "2");
            assertEquals(TransactionStatus.IDLE, conn.transactionStatus());
            assertSingleRow(conn.exec("SELECT count(*) FROM t"), "2");
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void copyIn(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            createTable(conn);
            PqResult copy = assertStart(conn, COPY_FROM, COPY_IN);
            assertEquals(2, copy.columnCount());
            assertEquals("", copy.fieldName(0));
            assertEquals("", copy.fieldName(1));
            conn.putCopyData(utf8(TWO_ROWS), 0, 13);
            conn.putCopyEnd(null);
            assertCopyDone(conn, "2");
            assertSingleRow(conn.exec("SELECT count(*) FROM t"), "2");
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void copyInInPieces(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            createTable(conn);
            assertStart(conn, COPY_FROM, COPY_IN);
            byte[] rows = utf8(TWO_ROWS);
            conn.putCopyData(rows, 0, 4);
            conn.putCopyData(rows, 4, 0);
            conn.putCopyData(rows, 4, 5);
            conn.putCopyData(rows, 9, 4);
            conn.putCopyEnd(null);
            assertCopyDone(conn, "2");
            assertSingleRow(conn.exec("SELECT count(*), min(y) FROM t"), "2", "ten");
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void copyOut(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            createTable(conn);
            assertCommand(conn.exec("INSERT INTO t VALUES (1, 'one'), (2, NULL)"), "INSERT 0 2");
            assertStart(conn, "COPY (SELECT x, y FROM t ORDER BY x) TO STDOUT", COPY_OUT);
            assertArrayEquals(utf8("1\tone\n"), conn.getCopyData());
            assertArrayEquals(utf8("2\t\\N\n"), conn.getCopyData());
            assertNull(conn.getCopyData());
            assertCopyDone(conn, "2");
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void copyFail(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            createTable(conn);
            assertStart(conn, COPY_FROM, COPY_IN);
            conn.putCopyEnd(ABORT_TEXT);
            assertCopyAborted(conn);
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void statementsAfterTheCopyInOneString(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            createTable(conn);
            assertStart(conn, "COPY t FROM STDIN; SELECT 5", COPY_IN);
            conn.putCopyEnd(null);
            assertCopyResult(conn.getResult(), "0");
            assertSingleRow(conn.getResult(), "5");
            assertNull(conn.getResult());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void argumentChecks(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            createTable(conn);
            assertStart(conn, COPY_FROM, COPY_IN);
            assertThrows(IndexOutOfBoundsException.class,
                () -> conn.putCopyData(new byte[4], 2, 3));
            assertFailure(BAD_ARGUMENT, "the error message contains a NUL character",
                assertThrows(PqException.class, () -> conn.putCopyEnd("a\0b")));
            conn.putCopyEnd("x");
            assertStatus(conn.getResult(), FATAL_ERROR);
            assertNull(conn.getResult());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void closedConnection(TestDatabase db) throws PqException {
        var conn = PqConnection.connect(db.conninfo());
        conn.close();
        assertEquals(CLOSED, assertThrows(PqException.class,
            () -> conn.putCopyData(new byte[] {'1'}, 0, 1)).kind());
        assertEquals(CLOSED, assertThrows(PqException.class, () -> conn.putCopyEnd(null)).kind());
        assertEquals(CLOSED, assertThrows(PqException.class, conn::getCopyData).kind());
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void copyOwnership(TestDatabase db) throws IOException {
        var child = CopyFaultFixture.run(Probe.class, db.conninfo());
        assertEquals(0, child.exitCode(), child::output);
        assertEquals("", child.output());
    }

    private static byte[] utf8(String text) {
        return text.getBytes(UTF_8);
    }

    private static void createTable(PqConnection conn) throws PqException {
        assertCommand(conn.exec("CREATE TEMP TABLE t (x int4, y text)"), "CREATE TABLE");
    }

    private static PqResult assertStart(PqConnection conn, String sql, int status)
            throws PqException {
        List<PqResult> results = conn.execAll(sql);
        assertEquals(1, results.size());
        PqResult result = results.get(0);
        assertStatus(result, status);
        return result;
    }

    private static void assertStatus(PqResult result, int status) {
        assertNotNull(result);
        assertEquals(status, result.status());
    }

    private static void assertCommand(PqResult result, String tag) {
        assertStatus(result, COMMAND_OK);
        assertEquals(tag, result.commandStatus());
    }

    private static void assertCopyResult(PqResult result, String count) {
        assertCommand(result, "COPY " + count);
        assertEquals(count, result.commandTuples());
    }

    private static void assertCopyDone(PqConnection conn, String count) throws PqException {
        assertCopyResult(conn.getResult(), count);
        assertNull(conn.getResult());
    }

    private static void assertCopyAborted(PqConnection conn) throws PqException {
        PqResult error = conn.getResult();
        assertStatus(error, FATAL_ERROR);
        assertEquals("57014", error.sqlState());
        assertEquals("COPY from stdin failed: stop it", error.errorField(DiagField.MESSAGE_PRIMARY));
        assertEquals("COPY t, line 1", error.errorField(DiagField.CONTEXT));
        assertNull(conn.getResult());
        assertEquals(TransactionStatus.IDLE, conn.transactionStatus());
    }

    private static void assertSingleRow(PqResult result, String... values) {
        assertStatus(result, TUPLES_OK);
        assertEquals(1, result.rowCount());
        assertEquals(values.length, result.columnCount());
        for (int i = 0; i < values.length; i++) {
            assertEquals(values[i], result.string(0, i));
            assertArrayEquals(utf8(values[i]), result.bytes(0, i));
        }
    }

    private static void assertFailure(int kind, String message, Throwable thrown) {
        PqException failure = assertInstanceOf(PqException.class, thrown);
        assertEquals(kind, failure.kind());
        assertEquals(message, failure.getMessage());
    }

    /** Exercises actual COPY ownership in the admitted private shim on the child main thread. */
    public static final class Probe {
        private final String conninfo;
        private long generation;

        private Probe(String conninfo) {
            this.conninfo = conninfo;
        }

        /**
         * Consumes the one-shot lease and runs the proof without another loading authority.
         * @param args the single private lease path
         * @throws Throwable if the proof fails, preserving the primary throwable
         */
        public static void main(String[] args) throws Throwable {
            assertEquals(1, args.length);
            assertEquals(Thread.class, Thread.currentThread().getClass());
            Path lease = Path.of(args[0]);
            String conninfo = CopyFaultFixture.readLease(lease);
            assertTrue(Files.notExists(lease, NOFOLLOW_LINKS), "COPY lease not unlinked");
            String mode = System.getProperty("stuntgres.test.mode");
            assertTrue("oracle".equals(mode) || "server".equals(mode), "wrong COPY child mode");
            Path dir = Path.of(System.getProperty("stuntgres.test.builddir")).resolve("libpq18");
            var libraries = List.of(dir.resolve("liblber-2.5.so.0"),
                dir.resolve("libldap-2.5.so.0"), dir.resolve("libpq.so.5.18"));
            for (Path file : libraries) {
                assertTrue(Files.isRegularFile(file, NOFOLLOW_LINKS));
                assertEquals(file, file.toRealPath());
            }
            assertEquals(String.join(":", libraries.stream().map(Path::toString).toList()),
                System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY));
            NativeLoader.ensureLoaded();
            assertEquals(libraries.get(2).toString(), PqLibrary.path());
            assertEquals("PQ", PqLibrary.prefix());
            assertEquals(180006, PqLibrary.libVersion());
            new Probe(conninfo).run();
        }

        private void run() throws Throwable {
            Proof data;
            try (var conn = PqConnection.connect(conninfo)) {
                startInput(conn);
                data = interval(conn, DATA, Fault.NONE, Expected.QUEUED, null);
                interval(conn, ZERO_DATA, Fault.NONE, Expected.NO_ENTRY, null);
                finishInput(conn);
            }
            try (var conn = PqConnection.connect(conninfo)) {
                startInput(conn);
                interval(conn, END_TEXT, Fault.NONE, Expected.QUEUED, null);
                assertCopyAborted(conn);
            }
            Proof row = healthyOutput();
            for (Operation op : List.of(DATA, END_TEXT)) {
                refuse(op, Fault.NONE, Expected.INPUT_REFUSED);
                inputFault(op, Fault.DENY, Expected.INPUT_DENIED, null);
                inputFault(op, Fault.DENY_SILENT, Expected.INPUT_DENIED, null);
                Proof pending = inputFault(op, Fault.INPUT_PENDING, Expected.INPUT_PENDING,
                    new RuntimeException("original COPY input failure"));
                inputFault(op, Fault.INPUT_PENDING, Expected.INPUT_PENDING,
                    new PqException(CALL_FAILED, "original COPY input failure"));
                rejectPendingInput(pending, op == DATA ? Action.OWNER_FREE : Action.HELPER_FREE);
            }
            rowFault(Fault.ARRAY_SILENT, null);
            rowFault(Fault.STORE_PENDING, new RuntimeException("original COPY store failure"));
            rowFault(Fault.STORE_PENDING,
                new PqException(CALL_FAILED, "original COPY store failure"));
            refuse(GET, Fault.NONE, Expected.OUTPUT_REFUSED);
            refuse(GET, Fault.REPORT_SILENT, Expected.OUTPUT_REFUSED);
            rejectRetirement(data, Action.OWNER_FREE, Token.ROW);
            rejectRetirement(row, Action.ROW_FREE, Token.INPUT);
            Receipt receipt = data.receipt();
            data.reject("wrong operation", new Receipt(END_TEXT, receipt.fault(),
                receipt.generation(), receipt.invocations(), receipt.events()), data.previous());
            data.reject("foreign fault scope", new Receipt(receipt.operation(), Fault.INPUT_PENDING,
                receipt.generation(), receipt.invocations(), receipt.events()), data.previous());
            data.reject("entry multiplicity", new Receipt(receipt.operation(), receipt.fault(),
                receipt.generation(), 0, receipt.events()), data.previous());
            data.reject("stale genuine replay", receipt, generation);
        }

        private static void startInput(PqConnection conn) throws PqException {
            assertCommand(conn.exec("CREATE TEMP TABLE t (x int4)"), "CREATE TABLE");
            assertStart(conn, COPY_FROM, COPY_IN);
        }

        private void finishInput(PqConnection conn) throws Throwable {
            interval(conn, END_NULL, Fault.NONE, Expected.QUEUED, null);
            assertCopyDone(conn, "1");
            assertSingleRow(conn.exec("SELECT x FROM t"), "42");
        }

        private Proof inputFault(Operation op, Fault fault, Expected expected, Throwable original)
                throws Throwable {
            Proof proof;
            try (var conn = PqConnection.connect(conninfo)) {
                startInput(conn);
                proof = interval(conn, op, fault, expected, original);
                interval(conn, DATA, Fault.NONE, Expected.QUEUED, null);
                finishInput(conn);
            }
            healthyOutput();
            return proof;
        }

        private void refuse(Operation op, Fault fault, Expected expected) throws Throwable {
            try (var conn = PqConnection.connect(conninfo)) {
                interval(conn, op, fault, expected, null);
            }
            healthyOutput();
        }

        private void rowFault(Fault fault, Throwable original) throws Throwable {
            output(fault, Expected.ROW_FAILED, original);
            healthyOutput();
        }

        private Proof healthyOutput() throws Throwable {
            return output(Fault.NONE, Expected.ROW, null);
        }

        private Proof output(Fault fault, Expected expected, Throwable original) throws Throwable {
            try (var conn = PqConnection.connect(conninfo)) {
                assertStart(conn, "COPY (SELECT 1) TO STDOUT", COPY_OUT);
                Proof proof = interval(conn, GET, fault, expected, original);
                interval(conn, GET, Fault.NONE, Expected.EOF, null);
                assertCopyDone(conn, "1");
                return proof;
            }
        }

        private Proof interval(PqConnection conn, Operation op, Fault fault, Expected expected,
                Throwable original) throws Throwable {
            int offset = op == DATA || op == ZERO_DATA ? 1 : 0;
            byte[] bytes = switch (op) {
                case DATA -> utf8("42\n");
                case END_TEXT -> utf8(ABORT_TEXT);
                case GET -> expected == Expected.ROW || expected == Expected.ROW_FAILED
                    ? utf8("1\n") : null;
                case ZERO_DATA, END_NULL -> null;
            };
            byte[] source = offset == 0 ? null : utf8("x42\nz");
            int size = bytes == null ? 0 : bytes.length;
            long previous = generation;
            Receipt receipt;
            Throwable primary = null;
            byte[] row = null;
            CopyFaultFixture.begin(op, fault, conn, offset, bytes, original);
            try {
                switch (op) {
                    case DATA, ZERO_DATA -> conn.putCopyData(source, offset, size);
                    case END_TEXT -> conn.putCopyEnd(ABORT_TEXT);
                    case END_NULL -> conn.putCopyEnd(null);
                    case GET -> row = conn.getCopyData();
                }
            } catch (Throwable failure) {
                primary = failure;
            } finally {
                try {
                    receipt = CopyFaultFixture.end();
                    CopyFaultFixture.validate(receipt, op, fault, expected, previous, size);
                    generation = receipt.generation();
                } catch (Throwable proofFailure) {
                    // A missing/invalid receipt fails the proof even for an expected throwable.
                    if (primary == null) throw proofFailure;
                    if (primary != proofFailure) primary.addSuppressed(proofFailure);
                    throw primary;
                } finally {
                    Reference.reachabilityFence(conn);
                }
            }
            assertOutcome(op, fault, expected, original, bytes, row, primary);
            return new Proof(receipt, expected, previous, size);
        }

        private static void assertOutcome(Operation op, Fault fault, Expected expected,
                Throwable original, byte[] bytes, byte[] row, Throwable thrown) throws Throwable {
            switch (expected) {
                case QUEUED, NO_ENTRY, ROW, EOF -> {
                    if (thrown != null) throw thrown;
                    if (expected == Expected.ROW) assertArrayEquals(bytes, row);
                    if (expected == Expected.EOF) assertNull(row);
                }
                case INPUT_REFUSED -> assertFailure(CALL_FAILED, op == DATA
                    ? "sending COPY data failed: no COPY in progress"
                    : "ending COPY failed: no COPY in progress", thrown);
                case INPUT_DENIED -> {
                    String oom = op == DATA ? "out of memory in the native shim (3 bytes)"
                        : "out of memory in the native shim (8 bytes)";
                    if (fault == Fault.DENY) assertFailure(OUT_OF_MEMORY, oom, thrown);
                    else assertFailure(CALL_FAILED, RESIDUAL, thrown);
                }
                case INPUT_PENDING -> assertSame(original, thrown);
                case ROW_FAILED -> {
                    if (fault == Fault.STORE_PENDING) assertSame(original, thrown);
                    else assertFailure(CALL_FAILED, RESIDUAL, thrown);
                }
                case OUTPUT_REFUSED -> assertFailure(CALL_FAILED, fault == Fault.NONE
                    ? "reading COPY data failed: no COPY in progress" : RESIDUAL, thrown);
            }
        }

        private static void rejectRetirement(Proof proof, Action action, Token wrongToken) {
            int n = proof.index(action);
            Event freed = proof.receipt().events().get(n);
            proof.mutate("wrong retirement token", e -> e.set(n,
                new Event(action, wrongToken, freed.value())));
            proof.mutate("wrong retirement extent", e -> e.set(n,
                new Event(action, freed.token(), freed.value() + 1)));
            proof.mutate("missing retirement", e -> e.remove(n));
            proof.mutate("duplicate retirement", e -> e.add(n, freed));
            proof.mutate("retirement after native return", e -> e.add(e.remove(n)));
        }

        private static void rejectPendingInput(Proof proof, Action release) {
            int free = proof.index(release);
            Action other = release == Action.OWNER_FREE ? Action.HELPER_FREE : Action.OWNER_FREE;
            proof.mutate("wrong early release action", e -> e.set(free,
                new Event(other, Token.INPUT, e.get(free).value())));
            int read = proof.index(Action.INPUT_REGION_PENDING);
            proof.mutate("pending region marked clean", e -> e.set(read,
                new Event(Action.INPUT_REGION, Token.INPUT, e.get(read).value())));
        }

        private record Proof(Receipt receipt, Expected expected, long previous, int bytes) {
            int index(Action action) {
                for (int i = 0; i < receipt.events().size(); i++) {
                    if (receipt.events().get(i).action() == action) return i;
                }
                throw new AssertionError("validated COPY receipt lacks " + action);
            }

            void mutate(String label, Consumer<List<Event>> change) {
                var events = new ArrayList<>(receipt.events());
                change.accept(events);
                reject(label, new Receipt(receipt.operation(), receipt.fault(), receipt.generation(),
                    receipt.invocations(), events), previous);
            }

            void reject(String label, Receipt candidate, long cursor) {
                assertThrows(AssertionError.class, () -> CopyFaultFixture.validate(candidate,
                    receipt.operation(), receipt.fault(), expected, cursor, bytes), label);
                CopyFaultFixture.validate(receipt, receipt.operation(), receipt.fault(), expected,
                    previous, bytes);
            }
        }
    }
}
