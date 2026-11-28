package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.pq.SessionFaultFixture.Scenario.*;

import java.io.IOException;
import java.lang.invoke.MethodHandle;
import java.lang.invoke.MethodHandles;
import java.lang.invoke.MethodType;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.pq.SessionFaultFixture.Action;
import org.stuntgres.pq.SessionFaultFixture.Event;
import org.stuntgres.pq.SessionFaultFixture.Receipt;
import org.stuntgres.pq.SessionFaultFixture.Reference;
import org.stuntgres.pq.SessionFaultFixture.Scenario;
import org.stuntgres.pq.SessionFaultFixture.Token;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.testing.Waits;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class PqConnectionTest {
    private static final String KNOWN_NAME = "server_encoding";
    private static final String CLOSED = "the connection is closed";
    private static final String RESIDUAL = "the native shim failed without an exception";
    private static final String PROBE_OK = "session ownership checked\n";

    @Test
    @Modes(Mode.NATIVE)
    void nativeSessionLifecycle(TestDatabase db) throws PqException {
        try (var peer = PqConnection.connect(db.conninfo())) {
            PqConnection owner = PqConnection.connect(db.conninfo());
            String ownerIsActive;
            int ownerPid;
            try {
                assertEquals(ConnStatus.OK, owner.status());
                assertEquals(ConnStatus.OK, peer.status());
                ownerPid = owner.backendPid();
                int peerPid = peer.backendPid();
                assertTrue(ownerPid > 0);
                assertTrue(peerPid > 0);
                assertNotEquals(ownerPid, peerPid);

                assertEquals(180000, owner.serverVersion());
                assertEquals("UTF8", owner.parameterStatus(KNOWN_NAME));
                assertEquals("UTF8", owner.parameterStatus("client_encoding"));
                assertEquals("on", owner.parameterStatus("standard_conforming_strings"));

                assertEquals(TransactionStatus.IDLE, owner.transactionStatus());
                assertEquals(ExecStatus.COMMAND_OK, owner.exec("BEGIN").status());
                assertEquals(TransactionStatus.INTRANS, owner.transactionStatus());
                assertEquals(ExecStatus.COMMAND_OK, owner.exec("ROLLBACK").status());
                assertEquals(TransactionStatus.IDLE, owner.transactionStatus());

                ownerIsActive = "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = "
                    + ownerPid + ")";
                assertTrue(sessionPresent(peer, ownerIsActive));
            } finally {
                owner.close();
            }

            assertTrue(owner.isClosed());
            Waits.until(10_000, "retirement of session " + ownerPid,
                () -> !sessionPresent(peer, ownerIsActive));
            owner.close();
            assertTrue(owner.isClosed());

            assertEquals(ConnStatus.OK, peer.status());
            PqResult result = peer.exec("SELECT 1");
            assertEquals(ExecStatus.TUPLES_OK, result.status());
            assertEquals(1, result.rowCount());
            assertEquals(1, result.columnCount());
            assertEquals("1", result.string(0, 0));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void sessionFacts(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertEquals(TransactionStatus.IDLE, conn.transactionStatus());
            assertTrue(conn.serverVersion() >= 180000);
            assertTrue(conn.backendPid() > 0);
            assertEquals("UTF8", conn.parameterStatus(KNOWN_NAME));
            assertEquals("UTF8", conn.parameterStatus("client_encoding"));
            assertEquals("on", conn.parameterStatus("standard_conforming_strings"));
            assertNull(conn.parameterStatus("no_such_parameter"));
            assertNotNull(conn.parameterStatus("server_version"));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void parameterNameWithNul(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            diagnostic(6, "the parameter name contains a NUL character",
                () -> conn.parameterStatus("a\0b"));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void twoConnectionsAreTwoSessions(TestDatabase db) throws PqException {
        try (var first = PqConnection.connect(db.conninfo());
                var second = PqConnection.connect(db.conninfo())) {
            assertNotEquals(first.backendPid(), second.backendPid());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void connectWithTimeLimit(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo(), 10000)) {
            assertEquals(ConnStatus.OK, conn.status());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void closedConnection(TestDatabase db) throws PqException {
        var conn = PqConnection.connect(db.conninfo());
        conn.close();
        diagnostic(5, CLOSED, conn::transactionStatus);
        diagnostic(5, CLOSED, () -> conn.parameterStatus("x"));
        diagnostic(5, CLOSED, conn::serverVersion);
        diagnostic(5, CLOSED, conn::backendPid);
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void connectFailure(TestDatabase db) {
        String missing = db.conninfo().replace("dbname='" + db.name() + "'", "dbname='no_such_db'");
        var error = assertThrows(PqException.class, () -> PqConnection.connect(missing).close());
        assertEquals(9, error.kind());
        assertTrue(error.getMessage().startsWith("connection to server at \"127.0.0.1\", port "),
            "expected leased server address");
        assertTrue(error.getMessage().endsWith(
            " failed: FATAL:  database \"no_such_db\" does not exist"),
            "expected missing database diagnosis");
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void sessionOwnership(TestDatabase db) throws IOException {
        var outcome = SessionFaultFixture.run(SessionProbe.class, db.conninfo());
        assertEquals(0, outcome.exitCode(), "SESSION ownership probe exit status");
        assertTrue(PROBE_OK.equals(outcome.output()), "unexpected SESSION ownership probe output");
    }

    private static boolean sessionPresent(PqConnection peer, String sql) {
        PqResult result;
        try {
            result = peer.exec(sql);
        } catch (PqException failure) {
            throw new AssertionError("could not observe session in pg_stat_activity", failure);
        }
        assertEquals(ExecStatus.TUPLES_OK, result.status());
        assertEquals(1, result.rowCount());
        assertEquals(1, result.columnCount());
        String present = result.string(0, 0);
        if ("t".equals(present)) {
            return true;
        }
        assertEquals("f", present);
        return false;
    }

    private static void diagnostic(int kind, String text, Executable operation) {
        var error = assertThrows(PqException.class, operation);
        assertEquals(kind, error.kind());
        assertTrue(text.equals(error.getMessage()), "expected diagnostic: " + text);
    }

    /** Runs the controlled SESSION ownership proof on the child main thread. */
    public static final class SessionProbe {
        private long previousGeneration;

        private SessionProbe() {
        }

        /**
         * Reads and retires the private lease, then runs the proof against admitted libpq.
         *
         * @param args the single private lease path
         * @throws Throwable if setup, a proof assertion or cleanup fails
         */
        public static void main(String[] args) throws Throwable {
            assertEquals(1, args.length);
            String conninfo = SessionFaultFixture.readLease(Path.of(args[0]));
            NativeLoader.ensureLoaded();
            assertEquals("PQ", PqLibrary.prefix());
            assertEquals(180006, PqLibrary.libVersion());
            new SessionProbe().verify(conninfo);
            System.out.print(PROBE_OK);
        }

        private void verify(String conninfo) throws Throwable {
            Method parameter = resolve(ConnSession.class, "parameterStatus0", long.class,
                byte[].class);
            Method transaction = resolve(ConnSession.class, "transactionStatus0", long.class);
            MethodHandle connect = MethodHandles.privateLookupIn(ConnBase.class,
                MethodHandles.lookup()).findStatic(ConnBase.class, "connect0",
                    MethodType.methodType(long.class, byte[].class, long.class));
            byte[] name = KNOWN_NAME.getBytes(UTF_8);
            byte[] malformed = "this is not a conninfo".getBytes(UTF_8);
            var inputOriginal = new IllegalStateException("original-input");
            var outputOriginal = new IllegalStateException("original-output");
            var callFailedOriginal = new PqException(8, "original-call-failed");

            Receipt known;
            Receipt input;
            Receipt output;
            try (var conn = PqConnection.connect(conninfo)) {
                Executable lookup = () -> conn.parameterStatus(KNOWN_NAME);
                known = knownValue(conn);
                interval(ABSENT, null, () -> assertNull(conn.parameterStatus("no_such_parameter")));

                input = pending(INPUT_PENDING, inputOriginal, lookup);
                recover(conninfo);
                interval(OUTPUT_NULL, null, () -> diagnostic(8, RESIDUAL, lookup));
                recover(conninfo);
                output = pending(OUTPUT_PENDING, outputOriginal, lookup);
                recover(conninfo);
                pending(OUTPUT_PENDING, callFailedOriginal, lookup);
                recover(conninfo);
            }

            Receipt zero = interval(ZERO_REPORT, null,
                () -> diagnostic(5, CLOSED, () -> invoke(parameter, 0L, name)));
            interval(ZERO_THROW, null, () -> {
                Object raw = invoke(parameter, 0L, name);
                assertSame(ConnSession.class, raw);
                diagnostic(8, RESIDUAL, () -> PqLibrary.checkedNullable(raw, ConnSession.class));
            });
            recover(conninfo);

            badBeforeStartup(connect, malformed);
            diagnostic(5, CLOSED, () -> invoke(transaction, 0L));
            interval(ZERO_SCALAR_THROW, null, () -> {
                int raw = (int) invoke(transaction, 0L);
                assertEquals(-1, raw);
                diagnostic(8, RESIDUAL, () -> PqLibrary.checkedNonnegative(raw));
            });
            recover(conninfo);

            assertEquals(15L, previousGeneration);
            rejectCorruptions(known, input, output, zero);
        }

        private Receipt knownValue(PqConnection conn) throws Throwable {
            return interval(KNOWN, null,
                () -> assertEquals("UTF8", conn.parameterStatus(KNOWN_NAME)));
        }

        private Receipt pending(Scenario scenario, Throwable original, Executable lookup)
                throws Throwable {
            return interval(scenario, original,
                () -> assertSame(original, assertThrows(original.getClass(), lookup)));
        }

        private void recover(String conninfo) throws Throwable {
            try (var fresh = PqConnection.connect(conninfo)) {
                knownValue(fresh);
            }
        }

        private Receipt interval(Scenario scenario, Throwable original, Executable body)
                throws Throwable {
            SessionFaultFixture.begin(scenario, original);
            Throwable primary = null;
            Receipt receipt = null;
            try {
                body.execute();
            } catch (Throwable failure) {
                primary = failure;
                throw failure;
            } finally {
                try {
                    receipt = SessionFaultFixture.end();
                } catch (Throwable cleanup) {
                    if (primary == null) throw cleanup;
                    suppress(primary, cleanup);
                }
            }
            SessionFaultFixture.validate(receipt, scenario, previousGeneration);
            previousGeneration = receipt.generation();
            return receipt;
        }

        private static void badBeforeStartup(MethodHandle connect, byte[] malformed)
                throws Throwable {
            // Allocate the receiver before acquiring the handle that ConnBase will own.
            try (var bad = new BadConnection(rawBad(connect, malformed))) {
                assertEquals(1, bad.status());
                assertEquals(4, bad.transactionStatus());
                assertEquals(0, bad.serverVersion());
                assertEquals(0, bad.backendPid());
                assertTrue("missing \"=\" after \"this\" in connection info string"
                    .equals(bad.errorMessage()), "expected bare conninfo parse diagnosis");
            }
        }

        private static long rawBad(MethodHandle connect, byte[] malformed) throws Throwable {
            long handle = (long) connect.invokeExact(malformed, 0L);
            if (handle == 0L) {
                throw new AssertionError("expected a nonzero BAD connection handle");
            }
            return handle;
        }

        private static void suppress(Throwable primary, Throwable cleanup) {
            if (cleanup != primary) primary.addSuppressed(cleanup);
        }

        private static Method resolve(Class<?> owner, String name, Class<?>... parameters)
                throws NoSuchMethodException {
            Method method = owner.getDeclaredMethod(name, parameters);
            method.setAccessible(true);
            return method;
        }

        private static Object invoke(Method method, Object... args) throws Throwable {
            try {
                return method.invoke(null, args);
            } catch (InvocationTargetException wrapped) {
                throw wrapped.getCause();
            }
        }

        private static final class BadConnection extends ConnSession {
            private BadConnection(long handle) {
                super(handle);
            }
        }

        private static void rejectCorruptions(Receipt known, Receipt input, Receipt output,
                Receipt zero) {
            var owner = new Event(Action.OWNER_FREE, Token.NAME);
            var helper = new Event(Action.HELPER_FREE, Token.NAME);
            rejectEvents(known, missing(known.events(), owner));
            rejectEvents(known, duplicate(known.events(), owner));
            rejectEvents(input, missing(input.events(), helper));
            rejectEvents(input, duplicate(input.events(), helper));
            rejectEvents(known, replace(known.events(), owner,
                new Event(Action.OWNER_FREE, Token.NONE)));
            rejectEvents(known, replace(known.events(), owner, helper));

            var refs = output.references();
            rejectReferences(output, missing(refs, Reference.DELETE));
            rejectReferences(output, duplicate(refs, Reference.DELETE));
            rejectReferences(output, replace(refs, Reference.STORE, Reference.CREATE));
            var wrongOrder = new ArrayList<>(refs);
            Collections.swap(wrongOrder, refs.indexOf(Reference.CREATE),
                refs.indexOf(Reference.STORE));
            rejectReferences(output, wrongOrder);

            reject(known, KNOWN, known.generation(), "wrong SESSION generation");
            rejectScenario(known, ABSENT);
            // These pairs have identical facts; use the untouched receipts to test provenance.
            rejectScenario(known, OUTPUT_NULL);
            rejectScenario(zero, ZERO_THROW);
        }

        private static <T> List<T> missing(List<T> facts, T fact) {
            var changed = new ArrayList<>(facts);
            changed.remove(changed.indexOf(fact));
            return changed;
        }

        private static <T> List<T> duplicate(List<T> facts, T fact) {
            var changed = new ArrayList<>(facts);
            int index = changed.indexOf(fact);
            changed.add(index, changed.get(index));
            return changed;
        }

        private static <T> List<T> replace(List<T> facts, T oldFact, T newFact) {
            var changed = new ArrayList<>(facts);
            changed.set(changed.indexOf(oldFact), newFact);
            return changed;
        }

        private static void rejectEvents(Receipt original, List<Event> changed) {
            var receipt = new Receipt(original.scenario(), original.generation(),
                original.invocations(), changed, original.references());
            reject(receipt, original.scenario(), original.generation() - 1,
                "wrong SESSION name ownership sequence");
        }

        private static void rejectReferences(Receipt original, List<Reference> changed) {
            var receipt = new Receipt(original.scenario(), original.generation(),
                original.invocations(), original.events(), changed);
            reject(receipt, original.scenario(), original.generation() - 1,
                "wrong SESSION JNI reference sequence");
        }

        private static void rejectScenario(Receipt receipt, Scenario scenario) {
            reject(receipt, scenario, receipt.generation() - 1, "wrong SESSION scenario");
        }

        private static void reject(Receipt receipt, Scenario scenario, long previous,
                String diagnostic) {
            var failure = assertThrows(AssertionError.class,
                () -> SessionFaultFixture.validate(receipt, scenario, previous));
            assertEquals(diagnostic, failure.getMessage());
        }
    }
}
