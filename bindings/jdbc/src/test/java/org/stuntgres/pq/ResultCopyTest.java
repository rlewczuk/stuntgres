package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.pq.ResultCopyFaultFixture.Action.ACQUIRE;
import static org.stuntgres.pq.ResultCopyFaultFixture.Action.CLEAR;
import static org.stuntgres.pq.ResultCopyFaultFixture.Action.OWNER_FREE;
import static org.stuntgres.pq.ResultCopyFaultFixture.Resource.PACKED;
import static org.stuntgres.pq.ResultCopyFaultFixture.Resource.RESULT;
import static org.stuntgres.pq.ResultCopyFaultFixture.Resource.SQL;
import static org.stuntgres.pq.ResultCopyFaultFixture.Scenario.ROWS;
import static org.stuntgres.pq.ResultCopyFaultFixture.Scenario.UNMATCHED;

import java.io.IOException;
import java.lang.ref.Reference;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.ResultCopyFaultFixture.Action;
import org.stuntgres.pq.ResultCopyFaultFixture.Event;
import org.stuntgres.pq.ResultCopyFaultFixture.Receipt;
import org.stuntgres.pq.ResultCopyFaultFixture.Resource;
import org.stuntgres.pq.ResultCopyFaultFixture.Scenario;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ResultCopyTest {
    private static final String ROW_SQL = "SELECT 1 AS a";
    private static final String NULL_EMPTY_SQL =
        "SELECT ''::text AS e, NULL::text AS n, ' '::text AS sp";
    private static final String DIVISION_SQL = "SELECT 1/0";
    private static final String RESIDUAL = "the native shim failed without an exception";
    private static final String REFUSAL = "the command failed: no connection to the server";

    @Test
    @Modes(Mode.NATIVE)
    void nativeResultSurvivesConnectionClose(TestDatabase db) throws PqException {
        PqResult result;
        try (var conn = PqConnection.connect(db.conninfo())) {
            result = conn.exec(NULL_EMPTY_SQL);
        }

        assertNotNull(result);
        assertEquals(ExecStatus.TUPLES_OK, result.status());
        assertEquals("SELECT 1", result.commandStatus());
        assertEquals(1, result.rowCount());
        assertEquals(3, result.columnCount());
        assertEquals("e", result.fieldName(0));
        assertEquals("n", result.fieldName(1));
        assertEquals("sp", result.fieldName(2));
        for (int column = 0; column < 3; column++) {
            assertEquals(25, result.typeOid(column));
            assertEquals(0, result.format(column));
        }
        assertNullAgainstEmpty(result);
        assertArrayEquals(new byte[0], result.bytes(0, 0));
        assertNull(result.bytes(0, 1));
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void rowsAndFields(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertRow(exec(conn, ROW_SQL));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void tableColumns(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult created = exec(conn, "CREATE TABLE t (x int4, y text)");
            assertEquals(ExecStatus.COMMAND_OK, created.status());
            assertEquals("CREATE TABLE", created.commandStatus());
            assertEquals("", created.commandTuples());

            PqResult inserted = exec(conn, "INSERT INTO t VALUES (1, 'one'), (2, NULL)");
            assertEquals(ExecStatus.COMMAND_OK, inserted.status());
            assertEquals("INSERT 0 2", inserted.commandStatus());
            assertEquals("2", inserted.commandTuples());

            PqResult result = exec(conn, "SELECT x, y FROM t ORDER BY x");
            assertEquals("SELECT 2", result.commandStatus());
            assertEquals(2, result.columnCount());
            assertEquals(2, result.rowCount());
            assertEquals("x", result.fieldName(0));
            assertEquals(23, result.typeOid(0));
            assertEquals(4, result.typeSize(0));
            assertEquals(1, result.tableColumn(0));
            assertNotEquals(0, result.tableOid(0));
            assertEquals("y", result.fieldName(1));
            assertEquals(25, result.typeOid(1));
            assertEquals(-1, result.typeSize(1));
            assertEquals(2, result.tableColumn(1));
            assertEquals("1", result.string(0, 0));
            assertEquals("one", result.string(0, 1));
            assertEquals("2", result.string(1, 0));
            assertTrue(result.isNull(1, 1));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void lastResultOfAString(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = exec(conn, "SELECT 1; SELECT 2 AS two");
            assertEquals("two", result.fieldName(0));
            assertEquals("2", result.string(0, 0));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void emptyStatement(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertEmpty(exec(conn, ""));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void errorFields(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertDivisionError(exec(conn, DIVISION_SQL));

            PqResult missing = exec(conn, "SELECT * FROM nope");
            assertDiagnostic(missing, "42P01", "relation \"nope\" does not exist", "15");
            assertEquals("ERROR:  relation \"nope\" does not exist\nLINE 1: SELECT * FROM nope\n"
                + " ".repeat(22) + "^", missing.errorMessage());

            PqResult syntax = exec(conn, "SELEC 1");
            assertDiagnostic(syntax, "42601", "syntax error at or near \"SELEC\"", "1");
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void nullAgainstEmpty(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertNullAgainstEmpty(exec(conn, NULL_EMPTY_SQL));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void text(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = exec(conn, "SELECT '😀' AS \"col😀\"");
            assertEquals("col😀", result.fieldName(0));
            assertEquals(0, result.fieldIndex("col😀"));
            assertEquals("😀", result.string(0, 0));
            assertArrayEquals(new byte[] {(byte) 0xf0, (byte) 0x9f, (byte) 0x98, (byte) 0x80},
                result.bytes(0, 0));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void largeValue(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = exec(conn, "SELECT repeat('x', 10485760) AS big, 'tail' AS t");
            int length = 10485760;
            assertEquals(length, result.length(0, 0));
            assertEquals(0, result.offset(0, 0));
            byte[] data = result.data();
            for (int i = 0; i < length; i++) {
                if (data[i] != 'x') {
                    fail("expected x at byte " + i + ", got " + data[i]);
                }
            }
            assertEquals(length, result.offset(0, 1));
            assertEquals("tail", result.string(0, 1));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void manyRows(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = exec(conn,
                "SELECT i, CASE WHEN i % 3 = 0 THEN NULL ELSE repeat('y', i % 50) END"
                    + " FROM generate_series(1, 10000) AS g(i)");
            assertEquals(10000, result.rowCount());
            for (int r = 0; r < 10000; r++) {
                int i = r + 1;
                assertEquals(Integer.toString(i), result.string(r, 0));
                boolean isNull = i % 3 == 0;
                assertEquals(isNull, result.isNull(r, 1));
                if (!isNull) {
                    assertEquals("y".repeat(i % 50), result.string(r, 1));
                }
            }
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void resultCopyOwnership(TestDatabase db) throws IOException {
        LoaderProbe.FailureOutcome outcome = ResultCopyFaultFixture.run(Probe.class, db.conninfo());
        assertEquals(0, outcome.exitCode(), outcome::output);
        assertEquals("", outcome.output());
    }

    private static PqResult exec(PqConnection conn, String sql) throws PqException {
        try {
            return ResultCopy.exec(conn.handle(), sql.getBytes(UTF_8));
        } finally {
            Reference.reachabilityFence(conn);
        }
    }

    private static void assertRow(PqResult result) {
        assertNotNull(result);
        assertEquals(ExecStatus.TUPLES_OK, result.status());
        assertEquals("SELECT 1", result.commandStatus());
        assertEquals("1", result.commandTuples());
        assertEquals(1, result.columnCount());
        assertEquals(1, result.rowCount());
        assertEquals("a", result.fieldName(0));
        assertEquals(23, result.typeOid(0));
        assertEquals(4, result.typeSize(0));
        assertEquals(-1, result.typeModifier(0));
        assertEquals(0, result.format(0));
        assertEquals(0, result.tableOid(0));
        assertEquals(0, result.tableColumn(0));
        assertEquals("1", result.string(0, 0));
    }

    private static void assertEmpty(PqResult result) {
        assertNotNull(result);
        assertEquals(ExecStatus.EMPTY_QUERY, result.status());
        assertEquals(0, result.columnCount());
        assertEquals(0, result.rowCount());
        assertEquals("", result.commandStatus());
    }

    private static void assertNullAgainstEmpty(PqResult result) {
        assertNotNull(result);
        assertFalse(result.isNull(0, 0));
        assertEquals("", result.string(0, 0));
        assertTrue(result.isNull(0, 1));
        assertEquals(" ", result.string(0, 2));
    }

    private static void assertDivisionError(PqResult result) {
        assertNotNull(result);
        assertEquals(ExecStatus.FATAL_ERROR, result.status());
        assertEquals(0, result.columnCount());
        assertEquals(0, result.rowCount());
        assertEquals("ERROR", result.errorField(DiagField.SEVERITY));
        assertEquals("ERROR", result.errorField(DiagField.SEVERITY_NONLOCALIZED));
        assertEquals("22012", result.errorField(DiagField.SQLSTATE));
        assertEquals("division by zero", result.errorField(DiagField.MESSAGE_PRIMARY));
        assertEquals("ERROR:  division by zero", result.errorMessage());
    }

    private static void assertDiagnostic(PqResult result, String state, String message,
            String position) {
        assertEquals(state, result.errorField(DiagField.SQLSTATE));
        assertEquals(message, result.errorField(DiagField.MESSAGE_PRIMARY));
        assertEquals(position, result.errorField(DiagField.STATEMENT_POSITION));
    }

    /** Runs the controlled RESULT-COPY ownership proof in the private fixture child. */
    public static final class Probe {
        private enum Outcome { ROW, EMPTY, NULL_EMPTY, SQL_ERROR, ORIGINAL, RESIDUAL, REFUSAL }

        private final String conninfo;
        private final Throwable ordinary = new IllegalStateException("original result copy fault");
        private final Throwable pending =
            new PqException(PqException.CALL_FAILED, "original result copy pending");
        private long previousGeneration;

        private Probe(String conninfo) {
            this.conninfo = conninfo;
        }

        /**
         * Runs the proof on this platform thread.
         *
         * @param args the single path to the one-shot database lease
         * @throws Throwable if loading, an interval or an assertion fails
         */
        public static void main(String[] args) throws Throwable {
            assertEquals(1, args.length);
            String conninfo = ResultCopyFaultFixture.readLease(Path.of(args[0]));
            NativeLoader.ensureLoaded();
            assertEquals("PQ", PqLibrary.prefix());
            assertEquals(180006, PqLibrary.libVersion());
            new Probe(conninfo).run();
        }

        private void run() throws Throwable {
            for (Scenario scenario : Scenario.values()) {
                switch (scenario) {
                    case ROWS -> {
                        long predecessor = previousGeneration;
                        Receipt clean = onLease(ROWS, ROW_SQL, null, Outcome.ROW);
                        rejectMutations(clean, predecessor);
                    }
                    case EMPTY -> onLease(scenario, "", null, Outcome.EMPTY);
                    case NULL_EMPTY -> onLease(scenario, NULL_EMPTY_SQL, null, Outcome.NULL_EMPTY);
                    case SQL_ERROR -> onLease(scenario, DIVISION_SQL, null, Outcome.SQL_ERROR);
                    case UNMATCHED -> onLease(scenario, ROW_SQL, ordinary, Outcome.ROW);
                    case BAD -> onBad(scenario, null, Outcome.REFUSAL);
                    case REPORT_LOOKUP_NULL, REPORT_CTOR_LOOKUP_NULL, REPORT_ARRAY_NULL,
                            REPORT_OBJECT_NULL, REPORT_THROW_NULL ->
                        onBad(scenario, null, Outcome.RESIDUAL);
                    case REPORT_THROW_PENDING -> onBad(scenario, pending, Outcome.ORIGINAL);
                    case AFTER_EXEC -> fault(scenario, ROW_SQL, pending);
                    case PACKED_REGION -> fault(scenario, DIVISION_SQL, ordinary);
                    case BEFORE_EXEC, INPUT_REGION, CAPACITY_PENDING, BYTE_ARRAY_PENDING,
                            INT_ARRAY_PENDING, NAME_REGION, META_REGION, STAGE_REGION,
                            INDEX_REGION, CLASS_PENDING, CTOR_PENDING, OBJECT_PENDING,
                            OBJECT_AFTER -> fault(scenario, ROW_SQL, ordinary);
                    case CAPACITY_NULL, BYTE_ARRAY_NULL, INT_ARRAY_NULL, DATA_NULL, ENDS_NULL,
                            PARAMS_NULL, CLASS_NULL, CTOR_NULL, OBJECT_NULL ->
                        fault(scenario, ROW_SQL, null);
                    default -> throw new AssertionError("unhandled RESULT-COPY scenario: "
                        + scenario);
                }
            }
        }

        private void fault(Scenario scenario, String sql, Throwable original) throws Throwable {
            Outcome expected = original == null ? Outcome.RESIDUAL : Outcome.ORIGINAL;
            onLease(scenario, sql, original, expected);
            recover();
        }

        private void onBad(Scenario scenario, Throwable original, Outcome expected)
                throws Throwable {
            try (var bad = ResultCopyFaultFixture.openBad()) {
                interval(bad, scenario, ROW_SQL, original, expected);
            }
            recover();
        }

        private void recover() throws Throwable {
            onLease(ROWS, ROW_SQL, null, Outcome.ROW);
        }

        private Receipt onLease(Scenario scenario, String sql, Throwable original, Outcome expected)
                throws Throwable {
            try (var conn = PqConnection.connect(conninfo)) {
                return interval(conn, scenario, sql, original, expected);
            }
        }

        private Receipt interval(ConnBase conn, Scenario scenario, String statement,
                Throwable original, Outcome expected) throws Throwable {
            byte[] sql = statement.getBytes(UTF_8);
            Receipt receipt = null;
            PqResult result = null;
            Throwable thrown = null;
            Throwable proofFailure = null;
            try {
                long handle = conn.handle();
                ResultCopyFaultFixture.begin(scenario, handle, original);
                try {
                    result = ResultCopy.exec(handle, sql);
                } catch (Throwable failure) {
                    thrown = failure;
                } finally {
                    try {
                        receipt = ResultCopyFaultFixture.end();
                    } catch (Throwable failure) {
                        proofFailure = failure;
                    }
                }
            } finally {
                Reference.reachabilityFence(conn);
            }

            if (proofFailure == null) {
                try {
                    ResultCopyFaultFixture.validate(receipt, scenario, previousGeneration);
                } catch (Throwable failure) {
                    proofFailure = failure;
                }
            }
            try {
                assertOutcome(expected, original, result, thrown);
            } catch (Throwable failure) {
                var report = new AssertionError("wrong checked result for " + scenario, failure);
                if (thrown != null && thrown != failure) {
                    report.addSuppressed(thrown);
                }
                if (proofFailure != null && proofFailure != failure && proofFailure != thrown) {
                    report.addSuppressed(proofFailure);
                }
                throw report;
            }
            if (proofFailure != null) {
                throw new AssertionError("unproved native ownership for " + scenario, proofFailure);
            }
            previousGeneration = receipt.generation();
            return receipt;
        }

        private static void assertOutcome(Outcome expected, Throwable original, PqResult result,
                Throwable thrown) throws Throwable {
            switch (expected) {
                case ROW -> assertRow(returned(result, thrown));
                case EMPTY -> assertEmpty(returned(result, thrown));
                case NULL_EMPTY -> assertNullAgainstEmpty(returned(result, thrown));
                case SQL_ERROR -> assertDivisionError(returned(result, thrown));
                case ORIGINAL -> {
                    assertNull(result);
                    assertSame(original, thrown);
                }
                case RESIDUAL, REFUSAL -> {
                    assertNull(result);
                    PqException failure = assertInstanceOf(PqException.class, thrown);
                    assertEquals(PqException.CALL_FAILED, failure.kind());
                    assertEquals(expected == Outcome.RESIDUAL ? RESIDUAL : REFUSAL,
                        failure.getMessage());
                }
            }
        }

        private static PqResult returned(PqResult result, Throwable thrown) throws Throwable {
            if (thrown != null) {
                throw thrown;
            }
            return result;
        }

        private static void rejectMutations(Receipt clean, long predecessor) {
            List<Event> facts = clean.events();
            int clear = eventIndex(facts, CLEAR, RESULT);
            int packedFree = eventIndex(facts, OWNER_FREE, PACKED);
            int sqlToken = facts.get(eventIndex(facts, ACQUIRE, SQL)).token();
            Event retirement = facts.get(clear);

            var missing = new ArrayList<>(facts);
            missing.remove(clear);
            reject("missing clear", withEvents(clean, missing), predecessor);

            var duplicate = new ArrayList<>(facts);
            duplicate.add(packedFree + 1, facts.get(packedFree));
            reject("duplicate packed free", withEvents(clean, duplicate), predecessor);

            var wrongToken = new ArrayList<>(facts);
            wrongToken.set(clear, new Event(CLEAR, RESULT, sqlToken, retirement.detail()));
            reject("wrong clear token", withEvents(clean, wrongToken), predecessor);

            var early = new ArrayList<>(facts);
            early.remove(clear);
            early.add(packedFree, retirement);
            reject("clear before packed free", withEvents(clean, early), predecessor);

            var retagged = new Receipt(UNMATCHED, clean.generation(), clean.invocations(), facts);
            reject("wrong scenario", retagged, predecessor);
            reject("replay", clean, clean.generation());
            var future = new Receipt(ROWS, clean.generation() + 1, clean.invocations(), facts);
            reject("future generation", future, predecessor);
        }

        private static int eventIndex(List<Event> facts, Action action, Resource resource) {
            for (int i = 0; i < facts.size(); i++) {
                Event event = facts.get(i);
                if (event.action() == action && event.resource() == resource) {
                    return i;
                }
            }
            throw new AssertionError("missing baseline fact: " + action + " " + resource);
        }

        private static Receipt withEvents(Receipt clean, List<Event> facts) {
            return new Receipt(clean.scenario(), clean.generation(), clean.invocations(), facts);
        }

        private static void reject(String mutation, Receipt receipt, long predecessor) {
            assertThrows(AssertionError.class,
                () -> ResultCopyFaultFixture.validate(receipt, ROWS, predecessor), mutation);
        }
    }
}
