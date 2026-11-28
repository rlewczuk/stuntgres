package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.ChildJvm;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnNoticesTest {
    private static final String CONTEXT = "PL/pgSQL function inline_code_block line 1 at RAISE";
    private static final String CLOSED = "the connection is closed";
    private static final String RESIDUAL = "the native shim failed without an exception";
    private static final String STARTUP_OUTPUT = "notices=1\n"
        + "WARNING:  invalid value for parameter \"default_text_search_config\": "
        + "\"no_such_config\"\n";

    @Test
    @Modes(Mode.NATIVE)
    void nativePostConnectNotice(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertTrue(conn.takeNotices().isEmpty());
            raise(conn, "native notice");
            List<PqNotice> notices = conn.takeNotices();
            assertEquals(1, notices.size());
            PqNotice notice = notices.get(0);
            assertEquals("NOTICE", notice.field(DiagField.SEVERITY));
            assertEquals("NOTICE", notice.field(DiagField.SEVERITY_NONLOCALIZED));
            assertEquals("00000", notice.field(DiagField.SQLSTATE));
            assertEquals("native notice", primary(notice));
            assertEquals("NOTICE:  native notice", notice.message());
            assertTrue(conn.takeNotices().isEmpty());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void noticeAndWarning(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            execDo(conn, "DO $$ BEGIN RAISE NOTICE 'hello %', 42; RAISE WARNING 'careful' "
                + "USING HINT = 'a hint', DETAIL = 'a detail'; END $$");
            List<PqNotice> notices = conn.takeNotices();
            assertEquals(2, notices.size());
            PqNotice notice = notices.get(0);
            assertEquals("NOTICE", notice.field(DiagField.SEVERITY));
            assertEquals("NOTICE", notice.field(DiagField.SEVERITY_NONLOCALIZED));
            assertEquals("00000", notice.field(DiagField.SQLSTATE));
            assertEquals("hello 42", primary(notice));
            assertEquals(CONTEXT, notice.field(DiagField.CONTEXT));
            assertEquals("NOTICE:  hello 42", notice.message());

            PqNotice warning = notices.get(1);
            assertEquals("WARNING", warning.field(DiagField.SEVERITY));
            assertEquals("WARNING", warning.field(DiagField.SEVERITY_NONLOCALIZED));
            assertEquals("01000", warning.field(DiagField.SQLSTATE));
            assertEquals("careful", primary(warning));
            assertEquals("a detail", warning.field(DiagField.MESSAGE_DETAIL));
            assertEquals("a hint", warning.field(DiagField.MESSAGE_HINT));
            assertEquals(CONTEXT, warning.field(DiagField.CONTEXT));
            assertEquals("WARNING:  careful\nDETAIL:  a detail\nHINT:  a hint", warning.message());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void takeEmptiesTheQueue(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertTrue(conn.takeNotices().isEmpty());
            raise(conn, "one");
            assertEquals(List.of("one"), primaries(conn.takeNotices()));
            assertTrue(conn.takeNotices().isEmpty());
        }
        assertAll("notice drain fault proofs", () -> {
            var child = LoaderProbe.runWithFaultAgent(FaultProbe.class, nativeProperties(),
                db.conninfo());
            assertChild("notice fault probe", child.exitCode(), "", child.output());
        }, () -> {
            Path buildDir = Path.of(System.getProperty("stuntgres.test.builddir"));
            var privateMode = PosixFilePermissions.asFileAttribute(
                PosixFilePermissions.fromString("rwx------"));
            Path evidenceDir = Files.createTempDirectory(buildDir, "notice-proof-", privateMode);
            NoticeFaultFixture.run(db.conninfo(), evidenceDir);
        });
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void noticesOfSeveralCallsAccumulateInOrder(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            raise(conn, "one");
            raise(conn, "two");
            raise(conn, "three");
            assertEquals(List.of("one", "two", "three"), primaries(conn.takeNotices()));
            assertTrue(conn.takeNotices().isEmpty());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void noticesBelongToTheirConnection(TestDatabase db) throws PqException {
        try (var a = PqConnection.connect(db.conninfo());
                var b = PqConnection.connect(db.conninfo())) {
            raise(a, "one");
            assertTrue(b.takeNotices().isEmpty());
            raise(b, "two");
            assertEquals(List.of("one"), primaries(a.takeNotices()));
            assertEquals(List.of("two"), primaries(b.takeNotices()));
            assertTrue(a.takeNotices().isEmpty());
            assertTrue(b.takeNotices().isEmpty());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void manyNotices(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            execDo(conn, "DO $$ BEGIN FOR i IN 1..1000 LOOP RAISE NOTICE 'n%', i; "
                + "END LOOP; END $$");
            List<PqNotice> notices = conn.takeNotices();
            assertEquals(1000, notices.size());
            assertEquals("n1", primary(notices.get(0)));
            assertEquals("n1000", primary(notices.get(999)));
            assertTrue(conn.takeNotices().isEmpty());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void closedConnection(TestDatabase db) throws PqException {
        var conn = PqConnection.connect(db.conninfo());
        try {
            raise(conn, "one");
            conn.close();
            assertDiagnostic(assertThrows(PqException.class, conn::takeNotices), 5, CLOSED);
        } finally {
            conn.close();
        }
        try (var fresh = PqConnection.connect(db.conninfo())) {
            assertTrue(fresh.takeNotices().isEmpty());
        }
    }

    @Test
    @Modes(Mode.ORACLE)
    void aWarningAtSessionStartIsQueuedNotPrinted(TestDatabase db) throws Throwable {
        String alterRole = "ALTER ROLE stuntgres IN DATABASE \"" + db.name() + "\" ";
        try (var setup = PqConnection.connect(db.conninfo())) {
            Throwable primary = null;
            try {
                assertEquals(ExecStatus.COMMAND_OK, setup.exec(alterRole
                    + "SET default_text_search_config = 'no_such_config'").status());
                var child = ChildJvm.run(NoticeProbe.class, nativeProperties(), List.of(),
                    db.conninfo());
                assertChild("startup notice probe", child.exitCode(), STARTUP_OUTPUT,
                    child.output());
            } catch (Throwable error) {
                primary = error;
                throw error;
            } finally {
                try {
                    assertEquals(ExecStatus.COMMAND_OK,
                        setup.exec(alterRole + "RESET default_text_search_config").status());
                } catch (Throwable reset) {
                    if (primary == null) {
                        throw reset;
                    }
                    if (reset != primary) {
                        primary.addSuppressed(reset);
                    }
                }
            }
        }
    }

    private static Map<String, String> nativeProperties() {
        return Map.of(
            NativeLoader.TEST_SHIM_PROPERTY, System.getProperty(NativeLoader.TEST_SHIM_PROPERTY),
            NativeLoader.TEST_LIBRARY_PROPERTY,
                System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY),
            NativeLoader.TEST_PREFIX_PROPERTY,
                System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY));
    }

    private static void assertChild(String probe, int exit, String expected, String output) {
        // A provider failure in either child may include connection details.
        assertEquals(0, exit, () -> probe + " failed; merged output withheld ("
            + output.length() + " characters)");
        assertTrue(expected.equals(output), () -> probe + " merged output did not match exactly; "
            + "expected " + expected.length() + " characters, got " + output.length()
            + " (output withheld)");
    }

    private static void assertDiagnostic(PqException error, int kind, String message) {
        assertEquals(kind, error.kind());
        assertEquals(message, error.getMessage());
    }

    private static void raise(PqConnection conn, String primary) throws PqException {
        execDo(conn, "DO $$ BEGIN RAISE NOTICE '" + primary + "'; END $$");
    }

    private static void execDo(PqConnection conn, String sql) throws PqException {
        PqResult result = conn.exec(sql);
        assertEquals(ExecStatus.COMMAND_OK, result.status());
        assertEquals("DO", result.commandStatus());
    }

    private static String primary(PqNotice notice) {
        return notice.field(DiagField.MESSAGE_PRIMARY);
    }

    private static List<String> primaries(List<PqNotice> notices) {
        return notices.stream().map(ConnNoticesTest::primary).toList();
    }

    /** Exercises fault boundaries in the ordinary shim in an isolated child JVM. */
    public static final class FaultProbe {
        private static final String TARGET = "org/stuntgres/pq/ConnNotices";
        private static final String DRAIN = "drainNotices0";
        private static final String STORE = "SetObjectArrayElement:after";
        private static final List<String> FULL = List.of("proof-one", "proof-two", "proof-three");
        private static final List<String> SUFFIX = List.of("proof-two", "proof-three");

        private FaultProbe() {
        }

        /** Runs all notice faults and followups against the supplied connection info. */
        public static void main(String[] args) throws Throwable {
            String conninfo = args[0];
            fault(conninfo, "EntryPending", 1, true, FULL);
            for (String op : List.of("FindClass", "NewObjectArray")) {
                allocationFaults(conninfo, op, 1, FULL);
            }
            for (int nth = 1; nth <= 4; nth++) {
                List<String> remainder = nth <= 2 ? FULL : SUFFIX;
                allocationFaults(conninfo, "NewByteArray", nth, remainder);
                fault(conninfo, "SetByteArrayRegion:after", nth, true, remainder);
                fault(conninfo, STORE, nth, true, remainder);
            }
            closeWithRetainedSuffix(conninfo);
            nativeClosedReporting(conninfo);
        }

        private static void allocationFaults(String conninfo, String op, int nth,
                List<String> expected) throws PqException {
            fault(conninfo, op, nth, false, expected);
            fault(conninfo, op, nth, true, expected);
        }

        private static void fault(String conninfo, String op, int nth, boolean pending,
                List<String> expected) throws PqException {
            try (var conn = PqConnection.connect(conninfo)) {
                queueProofNotices(conn);
                faultedDrain(conn, op, nth, pending);
                assertNotices(expected, conn.takeNotices());
                assertTrue(conn.takeNotices().isEmpty());
            }
            healthy(conninfo);
        }

        private static void closeWithRetainedSuffix(String conninfo) throws PqException {
            try (var conn = PqConnection.connect(conninfo)) {
                queueProofNotices(conn);
                faultedDrain(conn, STORE, 4, true);
                // The paired draining case identifies the suffix; leave it queued here.
            }
            healthy(conninfo);
        }

        private static void queueProofNotices(PqConnection conn) throws PqException {
            assertTrue(conn.takeNotices().isEmpty());
            execDo(conn, "DO $$ BEGIN RAISE NOTICE 'proof-one'; RAISE NOTICE 'proof-two'; "
                + "RAISE NOTICE 'proof-three'; END $$");
        }

        private static void faultedDrain(PqConnection conn, String op, int nth, boolean pending) {
            PqException original = pending ? new PqException(8, "original-call-failed") : null;
            Throwable actual = null;
            LoaderProbe.armFault(TARGET, DRAIN, op, nth, original, "");
            try {
                conn.takeNotices();
            } catch (Throwable error) {
                actual = error;
            } finally {
                LoaderProbe.disarmFault();
            }

            String scenario = op + " #" + nth + (pending ? " pending" : " NULL-only");
            if (pending) {
                assertSame(original, actual, scenario);
            } else {
                assertDiagnostic(assertInstanceOf(PqException.class, actual, scenario),
                    8, RESIDUAL);
            }
        }

        private static void nativeClosedReporting(String conninfo) throws Throwable {
            Method drain = ConnNotices.class.getDeclaredMethod(DRAIN, long.class);
            drain.setAccessible(true);
            try (var conn = PqConnection.connect(conninfo)) {
                assertTrue(conn.takeNotices().isEmpty());
                assertDiagnostic(assertThrows(PqException.class, () -> drainZero(drain)),
                    5, CLOSED);

                Object token;
                LoaderProbe.armFault(TARGET, DRAIN, "Throw", 1, null, "");
                try {
                    token = drainZero(drain);
                } finally {
                    LoaderProbe.disarmFault();
                }
                assertSame(ConnNotices.class, token);
                assertDiagnostic(assertThrows(PqException.class,
                    () -> PqLibrary.checkedNullable(token, ConnNotices.class)), 8, RESIDUAL);
            }
            healthy(conninfo);
        }

        private static Object drainZero(Method drain) throws Throwable {
            try {
                return drain.invoke(null, 0L);
            } catch (InvocationTargetException wrapper) {
                throw wrapper.getCause();
            }
        }

        private static void healthy(String conninfo) throws PqException {
            try (var conn = PqConnection.connect(conninfo)) {
                assertTrue(conn.takeNotices().isEmpty());
                raise(conn, "healthy");
                assertNotices(List.of("healthy"), conn.takeNotices());
                assertTrue(conn.takeNotices().isEmpty());
            }
        }

        private static void assertNotices(List<String> expected, List<PqNotice> actual) {
            assertEquals(expected.size(), actual.size());
            for (int i = 0; i < expected.size(); i++) {
                PqNotice notice = actual.get(i);
                String primary = expected.get(i);
                assertEquals(primary, primary(notice));
                assertEquals("00000", notice.field(DiagField.SQLSTATE));
                assertEquals("NOTICE:  " + primary, notice.message());
            }
        }
    }
}
