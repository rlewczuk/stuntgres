package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static java.nio.file.StandardOpenOption.WRITE;
import static java.nio.file.attribute.PosixFilePermissions.asFileAttribute;
import static java.nio.file.attribute.PosixFilePermissions.fromString;
import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.pq.LoaderProbe.ConnAction.*;
import static org.stuntgres.pq.LoaderProbe.ConnExit.HEALTHY;
import static org.stuntgres.pq.LoaderProbe.ConnFault.NONE;
import static org.stuntgres.pq.LoaderProbe.ConnObject.CONNINFO;
import static org.stuntgres.pq.LoaderProbe.ConnObject.PGCONN;
import static org.stuntgres.pq.LoaderProbe.ConnObject.WRAPPER;
import static org.stuntgres.pq.LoaderProbe.ConnStage.*;
import static org.stuntgres.pq.NativeLoader.TEST_LIBRARY_PROPERTY;
import static org.stuntgres.pq.NativeLoader.TEST_PREFIX_PROPERTY;
import static org.stuntgres.pq.NativeLoader.TEST_SHIM_PROPERTY;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.LoaderProbe.ConnAction;
import org.stuntgres.pq.LoaderProbe.ConnEvent;
import org.stuntgres.pq.LoaderProbe.ConnObject;
import org.stuntgres.pq.LoaderProbe.ConnReceipt;
import org.stuntgres.pq.LoaderProbe.ConnStage;
import org.stuntgres.pq.LoaderProbe.FailureOutcome;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER})
class ConnBaseConstructionTest {
    private static final String CHECKED = "connection construction checked\n";
    private static final String MISSING_FINISH = "connection construction missing FINISH\n";

    @Test
    void retireOnAbruptConstruction(TestDatabase db) {
        var outcome = runProbe(db);
        assertEquals(0, outcome.exitCode(), "connection construction: fixture child exit");
        if (MISSING_FINISH.equals(outcome.output())) {
            fail("connection construction: checked handle was not finished");
        }
        assertTrue(CHECKED.equals(outcome.output()), "connection construction: invalid capture");
    }

    private static FailureOutcome runProbe(TestDatabase db) {
        Path directory;
        try {
            directory = Files.createTempDirectory("conn-construction-",
                asFileAttribute(fromString("rwx------")));
        } catch (IOException | RuntimeException failure) {
            return fail("connection construction: private directory setup failed");
        }
        Path lease = directory.resolve("lease");
        try {
            try {
                Files.createFile(lease, asFileAttribute(fromString("rw-------")));
                Files.writeString(lease, db.conninfo(), UTF_8, WRITE);
            } catch (IOException | RuntimeException failure) {
                return fail("connection construction: private lease setup failed");
            }
            try {
                var props = Map.of(TEST_SHIM_PROPERTY, System.getProperty(TEST_SHIM_PROPERTY),
                    TEST_LIBRARY_PROPERTY, System.getProperty(TEST_LIBRARY_PROPERTY),
                    TEST_PREFIX_PROPERTY, System.getProperty(TEST_PREFIX_PROPERTY));
                Path owner = Path.of(System.getProperty("stuntgres.test.basedir"),
                    "src/main/c/sjni_conn.c");
                Path headers = Path.of(System.getProperty("stuntgres.test.builddir"), "jni");
                return LoaderProbe.runWithConnOwnershipFixture(ConstructionProbe.class, props,
                    owner, headers, lease.toAbsolutePath().toString());
            } catch (IOException | RuntimeException | Error failure) {
                // The helper's diagnostics may contain its private capture or process arguments.
                return fail("connection construction: fixture helper failed");
            }
        } finally {
            try {
                Files.deleteIfExists(lease);
                Files.delete(directory);
            } catch (IOException | RuntimeException failure) {
                fail("connection construction: private lease cleanup failed");
            }
        }
    }

    private static final class Conn extends ConnBase {
        Conn(long handle) { super(handle); }

        Conn(long handle, OutOfMemoryError original) { super(handle, original); }
    }

    /** Current-JDK child for the actual owner construction and ordinary control. */
    public static final class ConstructionProbe {
        private ConstructionProbe() { }

        /** Consumes the private lease and prints a marker only after verifying both traces. */
        public static void main(String[] args) throws Exception {
            Path lease = Path.of(args[0]);
            String conninfo = Files.readString(lease, UTF_8);
            Files.delete(lease);
            NativeLoader.ensureLoaded();
            assertEquals("PQ", PqLibrary.prefix());
            assertEquals(180006, PqLibrary.libVersion());

            var original = new OutOfMemoryError("injected State allocation failure");
            var abrupt = abruptConstruction(conninfo, original);
            var trace = new Trace(abrupt);
            trace.checkedOpen();
            if (!abrupt.invalid()) {
                trace.finish();
                LoaderProbe.validateConnOwnership(abrupt, HEALTHY);
            }
            // An invalid receipt qualifies only if it ends with checked open, with no FINISH.
            trace.end();

            var ordinary = ordinaryConstruction(conninfo);
            assertTrue(ordinary.generation() > abrupt.generation(),
                "expected a fresh ordinary ownership generation");
            var control = new Trace(ordinary);
            control.checkedOpen();
            control.status();
            control.message();
            control.finish();
            control.end();
            LoaderProbe.validateConnOwnership(ordinary, HEALTHY);
            System.out.print(abrupt.invalid() ? MISSING_FINISH : CHECKED);
        }

        private static ConnReceipt abruptConstruction(String conninfo, OutOfMemoryError original)
                throws PqException {
            ConnReceipt receipt;
            LoaderProbe.beginConnOwnership(NONE, null);
            try {
                Conn returned = null;
                try {
                    returned = new Conn(ConnBase.open(conninfo, 0), original);
                } catch (OutOfMemoryError failure) {
                    assertSame(original, failure, "expected the original allocation error");
                } finally {
                    if (returned != null) returned.close();
                }
                assertNull(returned, "abrupt construction returned an owner");
            } finally {
                receipt = LoaderProbe.endConnOwnership();
            }
            return receipt;
        }

        private static ConnReceipt ordinaryConstruction(String conninfo) throws PqException {
            ConnReceipt receipt;
            LoaderProbe.beginConnOwnership(NONE, null);
            try {
                var conn = new Conn(ConnBase.open(conninfo, 0));
                try {
                    assertFalse(conn.isClosed());
                    assertEquals(0, conn.status());
                    assertTrue(conn.errorMessage().isEmpty(), "expected empty connection message");
                } finally {
                    conn.close();
                }
                assertTrue(conn.isClosed());
                conn.close();
            } finally {
                receipt = LoaderProbe.endConnOwnership();
            }
            return receipt;
        }
    }

    private static final class Trace {
        private final ConnReceipt receipt;
        private ConnStage stage;
        private int invocation, index;

        Trace(ConnReceipt receipt) {
            this.receipt = receipt;
            assertTrue(receipt.generation() > 0, "expected a positive ownership generation");
            assertEquals(NONE, receipt.fault());
            assertEquals(0, receipt.hits());
        }

        void checkedOpen() {
            enter(CONNECT);
            row(ACQUIRE, CONNINFO, 0);
            row(ACQUIRE, WRAPPER, 0);
            row(CONNECT_INPUT, CONNINFO, 0);
            row(ACQUIRE, PGCONN, 0);
            row(FREE, CONNINFO, 0);
            row(NOTICE_INSTALL, WRAPPER, 0);
            row(PROVIDER_STATUS, PGCONN, 2);
            row(RETURN, WRAPPER, 1);
            status();
        }

        void status() {
            enter(STATUS);
            row(GUARD_OK, WRAPPER, 0);
            row(PROVIDER_STATUS, PGCONN, 0);
            row(RETURN, ConnObject.NONE, 0);
        }

        void message() {
            enter(MESSAGE);
            row(GUARD_OK, WRAPPER, 0);
            row(PROVIDER_MESSAGE, PGCONN, 0);
            row(MESSAGE_COPY, WRAPPER, 1);
            row(RETURN, ConnObject.NONE, 1);
        }

        void finish() {
            enter(FINISH);
            row(PQFINISH, PGCONN, 0);
            row(NOTICE_DISCARD, WRAPPER, 0);
            row(FREE, WRAPPER, 0);
            row(RETURN, ConnObject.NONE, 0);
        }

        void end() {
            assertEquals(index, receipt.events().size(), "unexpected extra ownership rows");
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
}
