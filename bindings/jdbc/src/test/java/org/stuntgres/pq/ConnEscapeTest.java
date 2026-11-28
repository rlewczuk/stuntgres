package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.pq.EscapeFaultFixture.Expected.*;
import static org.stuntgres.pq.EscapeFaultFixture.Fault.*;
import static org.stuntgres.pq.EscapeFaultFixture.Operation.*;

import java.io.IOException;
import java.lang.ref.Reference;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.StringJoiner;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.junit.jupiter.api.function.ThrowingSupplier;
import org.stuntgres.pq.EscapeFaultFixture.Expected;
import org.stuntgres.pq.EscapeFaultFixture.Fault;
import org.stuntgres.pq.EscapeFaultFixture.Operation;
import org.stuntgres.pq.EscapeFaultFixture.Receipt;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnEscapeTest {
    private static final String CLOSED = "the connection is closed";
    private static final String RESIDUAL = "the native shim failed without an exception";

    @Test
    @Modes(Mode.NATIVE)
    void nativeEscapingRoundTrip(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            String literal = "it's a \\ test";
            String identifier = "a\"b";
            String escapedLiteral = conn.escapeLiteral(literal);
            String escapedIdentifier = conn.escapeIdentifier(identifier);
            PqResult result = conn.exec("SELECT " + escapedLiteral + " AS " + escapedIdentifier);
            assertEquals(ExecStatus.TUPLES_OK, result.status());
            assertEquals(1, result.rowCount());
            assertEquals(1, result.columnCount());
            assertEquals(identifier, result.fieldName(0));
            assertEquals(literal, result.string(0, 0));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void literal(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertEquals(" E'it''s a \\\\ test'", conn.escapeLiteral("it's a \\ test"));
            assertEquals("''", conn.escapeLiteral(""));
            assertEquals("'plain'", conn.escapeLiteral("plain"));
            assertEquals("'😀'", conn.escapeLiteral("😀"));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void identifier(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertEquals("\"a\"\"b\"", conn.escapeIdentifier("a\"b"));
            assertEquals("\"Mixed Case\"", conn.escapeIdentifier("Mixed Case"));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void nul(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            diagnostic(6, "the text contains a NUL character", () -> conn.escapeLiteral("a\0b"));
            diagnostic(6, "the identifier contains a NUL character",
                () -> conn.escapeIdentifier("a\0b"));
        }
    }

    @Test
    void clientEncoding(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertEquals("UTF8", conn.clientEncoding());
            conn.setClientEncoding("LATIN1");
            assertEquals("LATIN1", conn.clientEncoding());
            conn.setClientEncoding("UTF8");
            assertEquals("UTF8", conn.clientEncoding());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void unknownEncoding(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            rejectedEncoding(conn);
            assertUtf8(conn);
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void closedConnection(TestDatabase db) throws PqException {
        var conn = PqConnection.connect(db.conninfo());
        conn.close();
        diagnostic(5, CLOSED, () -> conn.escapeLiteral("plain"));
        diagnostic(5, CLOSED, () -> conn.escapeIdentifier("Mixed Case"));
        diagnostic(5, CLOSED, conn::clientEncoding);
        diagnostic(5, CLOSED, () -> conn.setClientEncoding("UTF8"));
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void escapeOwnership(TestDatabase db) throws IOException {
        Path evidence = Path.of(System.getProperty("stuntgres.test.builddir"), "surefire-reports",
            "ConnEscapeTest-ownership-" + db.mode() + ".txt");
        Files.deleteIfExists(evidence);
        var outcome = EscapeFaultFixture.run(Probe.class, db.conninfo());
        String expected = expectedOutput();
        assertEquals(0, outcome.exitCode(), () -> nextExpectedLine(expected, outcome.output()));
        assertTrue(expected.equals(outcome.output()),
            () -> nextExpectedLine(expected, outcome.output()));
        Files.createDirectories(evidence.getParent());
        Files.writeString(evidence, outcome.output(), UTF_8);
    }

    private static void diagnostic(int kind, String message, Executable call) {
        var failure = assertThrows(PqException.class, call);
        assertEquals(kind, failure.kind());
        assertTrue(message.equals(failure.getMessage()), "expected diagnostic: " + message);
    }

    private static void rejectedEncoding(PqConnection conn) {
        var failure = assertThrows(PqException.class, () -> conn.setClientEncoding("NOPE"));
        assertEquals(8, failure.kind());
        assertTrue(failure.getMessage().startsWith("setting the client encoding failed: "));
        assertTrue(failure.getMessage().contains("NOPE"));
    }

    private static void assertUtf8(PqConnection conn) throws PqException {
        assertEquals("UTF8", conn.clientEncoding());
        assertEquals(ConnStatus.OK, conn.status());
    }

    private static String nextExpectedLine(String expected, String output) {
        // Diagnose divergence without printing any uncontrolled child data.
        int offset = 0;
        for (String line : expected.lines().toList()) {
            if (!output.startsWith(line + "\n", offset)) {
                return "ESCAPE ownership probe next expected line: " + line;
            }
            offset += line.length() + 1;
        }
        return "ESCAPE ownership probe after the expected transcript";
    }

    private static String row(Operation operation, Fault fault, String actions) {
        return operation + " " + fault + " " + actions + "\n";
    }

    private static String quoteRows(Operation operation) {
        String acquired = "ENTER_LIVE INPUT_ACQUIRE PROVIDER_QUOTE_ACQUIRED OWNER_FREE ";
        String ok = row(operation, NONE, acquired + "CONVERSION_ARRAY PROVIDER_FREE RETURN_ARRAY");
        String conversion = acquired + "CONVERSION_NULL PROVIDER_FREE RETURN_NULL";
        String providerNull = "ENTER_LIVE INPUT_ACQUIRE PROVIDER_QUOTE_NULL OWNER_FREE RETURN_NULL";
        String pending = row(operation, OUTPUT_PENDING, conversion) + ok
            + row(operation, ENTRY_PENDING, "ENTER_LIVE RETURN_NULL") + ok
            + row(operation, INPUT_PENDING,
                "ENTER_LIVE INPUT_ACQUIRE HELPER_FREE RETURN_NULL") + ok;
        return ok + row(operation, OUTPUT_NULL, conversion) + ok + pending.repeat(2)
            + row(operation, NONE, providerNull) + ok + row(operation, REPORT_THROW, providerNull)
            + ok + row(operation, NONE, "ENTER_ZERO RETURN_NULL") + ok
            + row(operation, REPORT_THROW, "ENTER_ZERO RETURN_NULL") + ok;
    }

    private static String expectedOutput() {
        String empty = row(LITERAL, NONE, "ENTER_LIVE INPUT_ACQUIRE PROVIDER_QUOTE_ACQUIRED "
            + "OWNER_FREE CONVERSION_ARRAY PROVIDER_FREE RETURN_ARRAY");
        String encoding = "ENTER_LIVE INPUT_ACQUIRE ";
        String restored = row(ENCODING, NONE, encoding + "PROVIDER_ENCODING_0 OWNER_FREE RETURN_0")
            .repeat(2);
        String denied = "ENTER_LIVE INPUT_DENIED RETURN_NEG2";
        String pending = row(ENCODING, ENTRY_PENDING, "ENTER_LIVE RETURN_NEG2") + restored
            + row(ENCODING, INPUT_PENDING, encoding + "HELPER_FREE RETURN_NEG2") + restored;
        String rejected = encoding + "PROVIDER_ENCODING_NEG1 OWNER_FREE RETURN_NEG1";
        return "ESCAPE PQ 180006\n" + empty + quoteRows(LITERAL) + quoteRows(IDENTIFIER)
            + restored + pending.repeat(2) + row(ENCODING, ENCODING_ALLOC_DENIED, denied) + restored
            + row(ENCODING, ENCODING_ALLOC_DENIED_THROW, denied) + restored
            + row(ENCODING, NONE, rejected) + restored
            + row(ENCODING, NONE, "ENTER_ZERO RETURN_NEG2") + restored
            + row(ENCODING, REPORT_THROW, "ENTER_ZERO RETURN_NEG2") + restored
            + "ESCAPE ownership complete: 76 receipts\n";
    }

    /** Runs the actual ESCAPE ownership proof on the child main thread. */
    public static final class Probe {
        private final Throwable[] originals = {new IllegalStateException("original ESCAPE failure"),
            new PqException(8, "original ESCAPE CALL_FAILED")};
        private long generation;

        private Probe() {
        }

        /**
         * Retires the private lease file, loads libpq and checks the ownership matrix.
         *
         * @param args the single private lease path
         * @throws Throwable if setup, an assertion or cleanup fails
         */
        public static void main(String[] args) throws Throwable {
            assertEquals(1, args.length);
            String conninfo = EscapeFaultFixture.readLease(Path.of(args[0]));
            NativeLoader.ensureLoaded();
            String prefix = PqLibrary.prefix();
            int version = PqLibrary.libVersion();
            assertEquals("PQ", prefix);
            assertEquals(180006, version);
            System.out.print("ESCAPE " + prefix + " " + version + "\n");
            var probe = new Probe();
            probe.verify(conninfo);
            System.out.print("ESCAPE ownership complete: " + probe.generation + " receipts\n");
        }

        private void verify(String conninfo) throws Throwable {
            try (var conn = PqConnection.connect(conninfo)) {
                assertUtf8(conn);
                interval(LITERAL, NONE, QUOTE_OK, null,
                    () -> assertEquals("''", conn.escapeLiteral("")));
                quotes(conn, LITERAL, "escapeLiteral0", "'plain'",
                    "escaping a literal failed: incomplete multibyte character",
                    () -> conn.escapeLiteral("plain"));
                quotes(conn, IDENTIFIER, "escapeIdentifier0", "\"Mixed Case\"",
                    "escaping an identifier failed: incomplete multibyte character",
                    () -> conn.escapeIdentifier("Mixed Case"));
                encoding(conn);
            }
        }

        private void quotes(PqConnection conn, Operation op, String name, String quoted,
                String providerDiagnostic, ThrowingSupplier<String> quote) throws Throwable {
            Executable recover = () -> interval(op, NONE, QUOTE_OK, null,
                () -> assertEquals(quoted, quote.get()));
            recover.execute();
            interval(op, OUTPUT_NULL, QUOTE_CONVERSION_FAILED, null,
                () -> diagnostic(8, RESIDUAL, quote::get));
            recover.execute();
            for (Throwable original : originals) {
                pending(op, OUTPUT_PENDING, QUOTE_CONVERSION_FAILED, original, quote::get, recover);
                pending(op, ENTRY_PENDING, ENTRY_REJECTED, original, quote::get, recover);
                pending(op, INPUT_PENDING, INPUT_FAILED, original, quote::get, recover);
            }

            Method method = nativeMethod(name);
            interval(op, NONE, QUOTE_PROVIDER_NULL, null,
                () -> diagnostic(8, providerDiagnostic, () -> malformedQuote(method, conn)));
            recover.execute();
            interval(op, REPORT_THROW, QUOTE_PROVIDER_NULL, null, () -> {
                byte[] out = (byte[]) malformedQuote(method, conn);
                assertNull(out);
                diagnostic(8, RESIDUAL, () -> PqLibrary.checkedRequired(out));
            });
            recover.execute();
            zeroHandle(op, method, recover);
        }

        private void encoding(PqConnection conn) throws Throwable {
            Executable change = () -> conn.setClientEncoding("LATIN1");
            Executable recover = () -> recoverEncoding(conn);
            recover.execute();
            for (Throwable original : originals) {
                pending(ENCODING, ENTRY_PENDING, ENTRY_REJECTED, original, change, recover);
                pending(ENCODING, INPUT_PENDING, INPUT_FAILED, original, change, recover);
            }
            interval(ENCODING, ENCODING_ALLOC_DENIED, ENCODING_DENIED, null,
                () -> diagnostic(4, "out of memory in the native shim (7 bytes)", change));
            recover.execute();
            // ENCODING_DENIED requires the observed native -2 with no provider call.
            interval(ENCODING, ENCODING_ALLOC_DENIED_THROW, ENCODING_DENIED, null,
                () -> diagnostic(8, RESIDUAL, change));
            recover.execute();
            interval(ENCODING, NONE, ENCODING_REJECTED, null, () -> rejectedEncoding(conn));
            recover.execute();
            zeroHandle(ENCODING, nativeMethod("setClientEncoding0"), recover);
        }

        private void recoverEncoding(PqConnection conn) throws Throwable {
            assertUtf8(conn);
            interval(ENCODING, NONE, ENCODING_OK, null, () -> conn.setClientEncoding("LATIN1"));
            assertEquals("LATIN1", conn.clientEncoding());
            interval(ENCODING, NONE, ENCODING_OK, null, () -> conn.setClientEncoding("UTF8"));
            assertUtf8(conn);
        }

        private void zeroHandle(Operation op, Method method, Executable recover) throws Throwable {
            byte[] input = (op == ENCODING ? "LATIN1" : "plain").getBytes(UTF_8);
            interval(op, NONE, ZERO_REJECTED, null,
                () -> diagnostic(5, CLOSED, () -> invoke(method, 0L, input)));
            recover.execute();
            interval(op, REPORT_THROW, ZERO_REJECTED, null, () -> {
                Object out = invoke(method, 0L, input);
                if (op == ENCODING) {
                    int code = (int) out;
                    assertEquals(-2, code);
                    diagnostic(8, RESIDUAL, () -> PqLibrary.checkedCode(code));
                } else {
                    assertNull(out);
                    diagnostic(8, RESIDUAL, () -> PqLibrary.checkedRequired(out));
                }
            });
            recover.execute();
        }

        private void pending(Operation op, Fault fault, Expected expected, Throwable original,
                Executable call, Executable recover) throws Throwable {
            interval(op, fault, expected, original,
                () -> assertSame(original, assertThrows(original.getClass(), call)));
            recover.execute();
        }

        private void interval(Operation op, Fault fault, Expected expected, Throwable original,
                Executable call) throws Throwable {
            EscapeFaultFixture.begin(op, fault, original);
            Throwable primary = null;
            Receipt receipt = null;
            try {
                call.execute();
            } catch (Throwable failure) {
                primary = failure;
                throw failure;
            } finally {
                try {
                    receipt = EscapeFaultFixture.end();
                } catch (Throwable cleanup) {
                    if (primary == null) throw cleanup;
                    if (primary != cleanup) primary.addSuppressed(cleanup);
                }
            }
            EscapeFaultFixture.validate(receipt, op, fault, expected, generation);
            generation = receipt.generation();
            var actions = new StringJoiner(" ");
            for (var event : receipt.events()) actions.add(event.action().name());
            System.out.print(row(receipt.operation(), receipt.fault(), actions.toString()));
        }

        private static Method nativeMethod(String name) throws NoSuchMethodException {
            Method method = ConnEscape.class.getDeclaredMethod(name, long.class, byte[].class);
            method.setAccessible(true);
            return method;
        }

        private static Object malformedQuote(Method method, PqConnection conn) throws Throwable {
            try {
                // A single truncated UTF-8 character, not representable via the Java text API.
                return invoke(method, conn.handle(), new byte[]{(byte) 0xc2});
            } finally {
                Reference.reachabilityFence(conn);
            }
        }

        private static Object invoke(Method method, long handle, byte[] input) throws Throwable {
            try {
                return method.invoke(null, handle, input);
            } catch (InvocationTargetException wrapped) {
                throw wrapped.getCause();
            }
        }
    }
}
