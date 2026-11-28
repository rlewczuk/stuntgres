package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.pq.ExecFaultFixture.Action.*;
import static org.stuntgres.pq.ExecFaultFixture.Resource.*;
import static org.stuntgres.pq.ExecFaultFixture.Scenario.*;
import static org.stuntgres.pq.PqException.*;

import java.io.IOException;
import java.lang.ref.Reference;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.function.Consumer;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.pq.ExecFaultFixture.Action;
import org.stuntgres.pq.ExecFaultFixture.Event;
import org.stuntgres.pq.ExecFaultFixture.Receipt;
import org.stuntgres.pq.ExecFaultFixture.Resource;
import org.stuntgres.pq.ExecFaultFixture.Scenario;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnExecTest {
    private static final String SELECT_ONE = "SELECT 1";
    private static final String SELECT_ELEVEN = "SELECT 11 AS a";
    private static final String TWO_ROWS_SQL = "SELECT 11 AS a; SELECT 22 AS b";
    private static final String RESIDUAL = "the native shim failed without an exception";

    @Test
    void execReturnsTheLastResult(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = conn.exec("SELECT 1; SELECT 2 AS two");
            assertSingleValue(result, "2");
            assertEquals("two", result.fieldName(0));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void everyResultOfAString(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            var results = conn.execAll("SELECT 1 AS a; CREATE TEMP TABLE t (x int4, y text); "
                + "INSERT INTO t VALUES (1, 'one'), (2, NULL); SELECT x, y FROM t ORDER BY x");
            assertEquals(4, results.size());
            assertNamedSelect(results.get(0), "a", "1");
            assertStatusAndTag(results.get(1), ExecStatus.COMMAND_OK, "CREATE TABLE");
            PqResult inserted = results.get(2);
            assertStatusAndTag(inserted, ExecStatus.COMMAND_OK, "INSERT 0 2");
            assertEquals("2", inserted.commandTuples());
            PqResult rows = results.get(3);
            assertStatusAndTag(rows, ExecStatus.TUPLES_OK, "SELECT 2");
            assertEquals(2, rows.rowCount());
            assertEquals(2, rows.columnCount());
            assertEquals("1", rows.string(0, 0));
            assertEquals("one", rows.string(0, 1));
            assertEquals("2", rows.string(1, 0));
            assertTrue(rows.isNull(1, 1));
            assertEquals(TransactionStatus.IDLE, conn.transactionStatus());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void errorInTheMiddleEndsTheString(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            var results = conn.execAll("SELECT 1; SELECT 1/0; SELECT 3");
            assertEquals(2, results.size());
            assertSingleValue(results.get(0), "1");
            PqResult error = results.get(1);
            assertEquals(ExecStatus.FATAL_ERROR, error.status());
            assertEquals("22012", error.errorField(DiagField.SQLSTATE));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void emptyString(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertEmpty(conn.execAll(""));
        }
    }

    @Test
    void sendAndCollectByHand(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            conn.sendQuery("SELECT 1; SELECT 2");
            assertSingleValue(conn.getResult(), "1");
            assertSingleValue(conn.getResult(), "2");
            assertNull(conn.getResult());
            assertNull(conn.getResult());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void transactionStatusFollowsTheSession(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            conn.exec("BEGIN");
            assertEquals(TransactionStatus.INTRANS, conn.transactionStatus());
            conn.exec("SELECT 1/0");
            assertEquals(TransactionStatus.INERROR, conn.transactionStatus());
            conn.exec("ROLLBACK");
            assertEquals(TransactionStatus.IDLE, conn.transactionStatus());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void nulInStatement(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            String sql = "SELECT '\0'";
            String message = "the statement contains a NUL character";
            assertPqFailure(BAD_ARGUMENT, message, () -> conn.exec(sql));
            assertPqFailure(BAD_ARGUMENT, message, () -> conn.sendQuery(sql));
            assertSingleValue(conn.exec(SELECT_ONE), "1");
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void loneSurrogateBecomesQuestionMark(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertSingleValue(conn.exec("SELECT 'lone \uD800 surrogate'"), "lone ? surrogate");
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void lostConnection(TestDatabase db) throws PqException {
        try (var issuer = PqConnection.connect(db.conninfo());
                var victim = PqConnection.connect(db.conninfo())) {
            assertSingleValue(issuer.exec("SELECT pg_terminate_backend(" + victim.backendPid()
                + ")"), "t");
            try {
                assertEquals(ExecStatus.FATAL_ERROR, victim.exec(SELECT_ONE).status());
            } catch (PqException failure) {
                assertEquals(CALL_FAILED, failure.kind());
            }
            assertEquals(ConnStatus.BAD, victim.status());
            assertPqFailure(CALL_FAILED, "the command failed: no connection to the server",
                () -> victim.exec(SELECT_ONE));
            assertPqFailure(CALL_FAILED, "sending the statement failed: no connection to the server",
                () -> victim.sendQuery(SELECT_ONE));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void closedConnection(TestDatabase db) throws PqException {
        PqConnection conn = PqConnection.connect(db.conninfo());
        conn.close();
        String message = "the connection is closed";
        assertPqFailure(CLOSED, message, () -> conn.exec(SELECT_ONE));
        assertPqFailure(CLOSED, message, () -> conn.sendQuery(SELECT_ONE));
        assertPqFailure(CLOSED, message, conn::getResult);
        assertPqFailure(CLOSED, message, () -> conn.execAll(SELECT_ONE));
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void copyOutStopsAfterCopyResult(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            var results = conn.execAll("SELECT 1; COPY (SELECT 2) TO STDOUT; SELECT 3");
            assertEquals(2, results.size());
            assertSingleValue(results.get(0), "1");
            assertEquals(ExecStatus.COPY_OUT, results.get(1).status());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void execOwnership(TestDatabase db) throws IOException {
        LoaderProbe.FailureOutcome outcome = ExecFaultFixture.run(Probe.class, db.conninfo());
        assertEquals(0, outcome.exitCode(), outcome::output);
        assertEquals("", outcome.output(), "unexpected merged EXEC child output");
    }

    private static void assertSingleValue(PqResult result, String value) {
        assertNotNull(result);
        assertEquals(ExecStatus.TUPLES_OK, result.status());
        assertEquals(1, result.rowCount());
        assertEquals(1, result.columnCount());
        assertEquals(value, result.string(0, 0));
    }

    private static void assertNamedSelect(PqResult result, String field, String value) {
        assertSingleValue(result, value);
        assertEquals("SELECT 1", result.commandStatus());
        assertEquals(field, result.fieldName(0));
    }

    private static void assertStatusAndTag(PqResult result, int status, String tag) {
        assertNotNull(result);
        assertEquals(status, result.status());
        assertEquals(tag, result.commandStatus());
    }

    private static void assertEmpty(List<PqResult> results) {
        assertEquals(1, results.size());
        PqResult result = results.get(0);
        assertStatusAndTag(result, ExecStatus.EMPTY_QUERY, "");
        assertEquals(0, result.rowCount());
        assertEquals(0, result.columnCount());
        assertEquals("", result.commandTuples());
    }

    private static void assertPqFailure(int kind, String message, Executable call) {
        assertPqFailure(kind, message, assertThrows(PqException.class, call));
    }

    private static void assertPqFailure(int kind, String message, Throwable thrown) {
        PqException failure = assertInstanceOf(PqException.class, thrown);
        assertEquals(kind, failure.kind());
        assertEquals(message, failure.getMessage());
    }

    /** Runs the EXEC ownership proof on the private shim in the fixture child. */
    public static final class Probe {
        private final String conninfo;
        private long generation;

        private Probe(String conninfo) {
            this.conninfo = conninfo;
        }

        /**
         * Consumes a one-shot lease and runs the proof on this platform thread.
         *
         * @param args the single path to the one-shot database lease
         * @throws IOException if the lease cannot be consumed
         * @throws PqException if loading or connecting fails
         */
        public static void main(String[] args) throws IOException, PqException {
            assertEquals(1, args.length, "EXEC child needs one lease path");
            Path lease = Path.of(args[0]);
            String conninfo = ExecFaultFixture.readLease(lease);
            assertTrue(Files.notExists(lease), "EXEC lease was not unlinked before loading");
            String mode = System.getProperty("stuntgres.test.mode");
            assertTrue("oracle".equals(mode) || "server".equals(mode), "wrong EXEC child mode");
            String chain = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY, "");
            Path provider = Path.of(chain.substring(chain.lastIndexOf(':') + 1));
            assertTrue(provider.isAbsolute()
                && provider.endsWith(Path.of("target", "libpq18", "libpq.so.5.18")),
                "wrong EXEC child provider admission");
            NativeLoader.ensureLoaded();
            assertEquals("PQ", PqLibrary.prefix());
            assertEquals(180006, PqLibrary.libVersion());
            assertEquals(provider.toString(), PqLibrary.path());
            new Probe(conninfo).run();
        }

        private void run() throws PqException {
            Receipt end;
            try (var conn = PqConnection.connect(conninfo)) {
                interval(conn, SEND_ACCEPT, null);
                interval(conn, SEND_REFUSE, null);
                assertSingleValue(conn.getResult(), "1");
                end = interval(conn, END, null);
            }
            long previous = generation;
            Receipt healthy = onLease(TWO_ROWS, null);
            onLease(EMPTY, null);
            rejectHealthyMutations(healthy, previous);

            for (Scenario fault : List.of(SEND_ENTRY, SEND_REGION, SEND_OOM, SEND_REPORT_NULL,
                    RESULT_PENDING, RESULT_TWO_NULL, RESULT_REGION)) {
                Throwable original = switch (fault) {
                    case SEND_REGION -> new PqException(CALL_FAILED, "original SQL copy fault");
                    case SEND_ENTRY, RESULT_PENDING, RESULT_REGION ->
                        new IllegalStateException("original " + fault);
                    default -> null;
                };
                previous = generation;
                Receipt receipt = onLease(fault, original);
                onLease(TWO_ROWS, null);
                if (fault == RESULT_TWO_NULL) {
                    var extra = new ArrayList<>(receipt.events());
                    extra.addAll(end.events());
                    reject(receipt, previous, "third get after conversion failure",
                        new Receipt(fault, receipt.generation(),
                            receipt.invocations() + end.invocations(), extra));
                } else if (fault == RESULT_REGION) {
                    rejectRegionMutations(receipt, previous);
                }
            }
            assertEquals(19L, generation, "final validated EXEC generation");
        }

        private Receipt onLease(Scenario scenario, Throwable original) throws PqException {
            try (var conn = PqConnection.connect(conninfo)) {
                return interval(conn, scenario, original);
            }
        }

        private Receipt interval(PqConnection conn, Scenario scenario, Throwable original)
                throws PqException {
            Receipt receipt = null;
            List<PqResult> rows = null;
            PqResult next = null;
            Throwable thrown = null;
            Throwable proofFailure = null;
            try {
                ExecFaultFixture.begin(scenario, conn.handle(), original);
                try {
                    switch (scenario) {
                        case SEND_ACCEPT, SEND_ENTRY, SEND_REGION, SEND_OOM, SEND_REPORT_NULL ->
                            conn.sendQuery(SELECT_ONE);
                        case SEND_REFUSE -> conn.sendQuery("SELECT 2");
                        case END -> next = conn.getResult();
                        case TWO_ROWS -> {
                            rows = conn.execAll(TWO_ROWS_SQL);
                            next = conn.getResult();
                        }
                        case EMPTY -> rows = conn.execAll("");
                        case RESULT_PENDING, RESULT_REGION -> {
                            conn.sendQuery(SELECT_ELEVEN);
                            next = conn.getResult();
                        }
                        case RESULT_TWO_NULL -> rows = conn.execAll(TWO_ROWS_SQL);
                    }
                } catch (Throwable failure) {
                    thrown = failure;
                } finally {
                    try {
                        receipt = ExecFaultFixture.end();
                        ExecFaultFixture.validate(receipt, scenario, generation);
                        generation = receipt.generation();
                    } catch (Throwable failure) {
                        proofFailure = failure;
                    }
                }
            } finally {
                Reference.reachabilityFence(conn);
            }

            try {
                assertOutcome(scenario, original, rows, next, thrown);
            } catch (Throwable failure) {
                var report = new AssertionError("wrong checked EXEC outcome for " + scenario,
                    failure);
                if (thrown != null && thrown != failure) {
                    report.addSuppressed(thrown);
                }
                if (proofFailure != null && proofFailure != failure && proofFailure != thrown) {
                    report.addSuppressed(proofFailure);
                }
                throw report;
            }
            if (proofFailure != null) {
                throw new AssertionError("unproved EXEC ownership for " + scenario, proofFailure);
            }
            return receipt;
        }

        private static void assertOutcome(Scenario scenario, Throwable original,
                List<PqResult> rows, PqResult next, Throwable thrown) {
            switch (scenario) {
                case SEND_REFUSE -> assertPqFailure(CALL_FAILED,
                    "sending the statement failed: another command is already in progress", thrown);
                case SEND_ACCEPT, END -> {
                    assertNull(thrown);
                    assertNull(next);
                }
                case TWO_ROWS -> {
                    assertNull(thrown);
                    assertNotNull(rows);
                    assertEquals(2, rows.size());
                    assertNamedSelect(rows.get(0), "a", "11");
                    assertNamedSelect(rows.get(1), "b", "22");
                    assertNull(next);
                }
                case EMPTY -> {
                    assertNull(thrown);
                    assertNotNull(rows);
                    assertEmpty(rows);
                }
                case SEND_ENTRY, SEND_REGION, RESULT_PENDING, RESULT_REGION -> {
                    assertSame(original, thrown);
                    assertNull(next);
                }
                case SEND_OOM -> assertPqFailure(OUT_OF_MEMORY,
                    "out of memory in the native shim (9 bytes)", thrown);
                case SEND_REPORT_NULL, RESULT_TWO_NULL -> {
                    assertPqFailure(CALL_FAILED, RESIDUAL, thrown);
                    assertNull(rows, "conversion failure must not return even a partial list");
                }
            }
        }

        private static void rejectHealthyMutations(Receipt receipt, long previous) {
            List<Event> facts = receipt.events();
            int sql = index(receipt, OWNER_FREE, SQL, 0);
            int clear = index(receipt, CLEAR, RESULT, 0);
            int secondClear = index(receipt, CLEAR, RESULT, clear + 1);
            int packed = index(receipt, OWNER_FREE, PACKED, 0);
            int guard = index(receipt, GUARD, RESULT, 0);
            int sendReturn = index(receipt, SEND_RETURN, NONE, 0);
            int getReturn = index(receipt, GET_RETURN, NONE, 0);

            rejectEvents(receipt, previous, "missing SQL free", e -> e.remove(sql));
            rejectEvents(receipt, previous, "duplicate SQL free", e -> e.add(sql, e.get(sql)));
            rejectEvents(receipt, previous, "wrong SQL free token",
                e -> replace(e, sql, facts.get(clear).token(), facts.get(sql).detail()));
            // Both clear events have the same action, resource and detail; only tokens differ.
            rejectEvents(receipt, previous, "swapped clear tokens",
                e -> Collections.swap(e, clear, secondClear));
            rejectEvents(receipt, previous, "missing clear", e -> e.remove(clear));
            rejectEvents(receipt, previous, "clear before packed free",
                e -> e.add(packed, e.remove(clear)));
            rejectEvents(receipt, previous, "wrong guard detail",
                e -> replace(e, guard, facts.get(guard).token(), 1));
            rejectEvents(receipt, previous, "wrong send return", e -> replace(e, sendReturn, 0, 0));
            rejectEvents(receipt, previous, "wrong get return", e -> replace(e, getReturn, 0, 2));
            reject(receipt, previous, "wrong invocation count", new Receipt(receipt.scenario(),
                receipt.generation(), receipt.invocations() - 1, facts));
            reject(receipt, previous, "wrong scenario",
                new Receipt(EMPTY, receipt.generation(), receipt.invocations(), facts));
            reject(receipt, previous, "future generation", new Receipt(receipt.scenario(),
                receipt.generation() + 1, receipt.invocations(), facts));

            var supplied = new ArrayList<>(facts);
            Receipt detached = new Receipt(receipt.scenario(), receipt.generation(),
                receipt.invocations(), supplied);
            supplied.remove(sql);
            assertEquals(facts, detached.events(), "detached " + receipt.scenario() + " events");
            assertThrows(UnsupportedOperationException.class, () -> detached.events().remove(sql),
                "immutable " + receipt.scenario() + " events");
            reject(receipt, receipt.generation(), "replayed generation", detached);
        }

        private static void rejectRegionMutations(Receipt receipt, long previous) {
            int stage = index(receipt, OWNER_FREE, STAGE, 0);
            int indexFree = index(receipt, OWNER_FREE, INDEX, 0);
            int region = index(receipt, REGION_PENDING, INDEX, 0);
            rejectEvents(receipt, previous, "missing temporary free", e -> e.remove(stage));
            rejectEvents(receipt, previous, "duplicate temporary free",
                e -> e.add(stage, e.get(stage)));
            rejectEvents(receipt, previous, "STAGE free with INDEX token",
                e -> replace(e, stage, e.get(indexFree).token(), e.get(stage).detail()));
            rejectEvents(receipt, previous, "temporary free before index store",
                e -> e.add(region, e.remove(stage)));
        }

        private static int index(Receipt receipt, Action action, Resource resource, int start) {
            for (int i = start; i < receipt.events().size(); i++) {
                Event event = receipt.events().get(i);
                if (event.action() == action && event.resource() == resource) {
                    return i;
                }
            }
            throw new AssertionError(receipt.scenario() + " lacks " + action + " " + resource);
        }

        private static void replace(List<Event> events, int index, int token, int detail) {
            Event original = events.get(index);
            events.set(index, new Event(original.action(), original.resource(), token, detail));
        }

        private static void rejectEvents(Receipt receipt, long previous, String label,
                Consumer<List<Event>> mutation) {
            var events = new ArrayList<>(receipt.events());
            mutation.accept(events);
            reject(receipt, previous, label, new Receipt(receipt.scenario(), receipt.generation(),
                receipt.invocations(), events));
        }

        private static void reject(Receipt receipt, long previous, String label, Receipt mutant) {
            assertThrows(AssertionError.class,
                () -> ExecFaultFixture.validate(mutant, receipt.scenario(), previous),
                receipt.scenario() + ": " + label);
        }
    }
}
