package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;

import java.io.IOException;
import java.util.Arrays;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnParamsTest {
    @Test
    void typedAndUntyped(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = conn.execParams(
                "SELECT $1::int4 + 1 AS n, $2::text AS t, $3::text IS NULL AS isnull, "
                    + "$4::text AS empty",
                new int[] {23, 0, 0, 25},
                new byte[][] {utf8("41"), utf8("zażółć 😀"), null, new byte[0]}, null);
            assertEquals(ExecStatus.TUPLES_OK, result.status());
            assertEquals(23, result.typeOid(0));
            assertEquals(25, result.typeOid(1));
            assertEquals(16, result.typeOid(2));
            assertEquals(25, result.typeOid(3));
            assertEquals("42", result.string(0, 0));
            assertEquals("zażółć 😀", result.string(0, 1));
            assertEquals("t", result.string(0, 2));
            assertFalse(result.isNull(0, 3));
            assertEquals("", result.string(0, 3));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void serverDecidesTypes(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = conn.execParams("SELECT $1 AS untyped", null,
                new byte[][] {utf8("x")}, null);
            assertEquals(25, result.typeOid(0));
            assertEquals("x", result.string(0, 0));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void noParameters(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = conn.execParams("SELECT 7", null, new byte[0][], null);
            assertEquals(ExecStatus.TUPLES_OK, result.status());
            assertEquals("7", result.string(0, 0));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void nullAgainstEmpty(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = conn.execParams(
                "SELECT $1::text IS NULL, $2::text IS NULL, $2::text = ''", null,
                new byte[][] {null, new byte[0]}, null);
            assertEquals("t", result.string(0, 0));
            assertEquals("f", result.string(0, 1));
            assertEquals("t", result.string(0, 2));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void conversionErrorIsAResult(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertEquals(ExecStatus.COMMAND_OK,
                conn.exec("CREATE TEMP TABLE t (x int4, y text)").status());
            PqResult result = conn.execParams("INSERT INTO t VALUES ($1, $2)", null,
                new byte[][] {utf8("abc"), null}, null);
            assertEquals(ExecStatus.FATAL_ERROR, result.status());
            assertEquals("22P02", result.sqlState());
            assertEquals("invalid input syntax for type integer: \"abc\"",
                result.errorField(DiagField.MESSAGE_PRIMARY));
            assertEquals("unnamed portal parameter $1 = '...'",
                result.errorField(DiagField.CONTEXT));
        }
    }

    @Test
    void binaryFormat(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = conn.execParams("SELECT $1 + 1", new int[] {23},
                new byte[][] {{0, 0, 1, 0}}, new int[] {1});
            assertEquals("257", result.string(0, 0));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void nulInATextParameterIsRefused(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            assertBadArgument("parameter $1 contains a NUL character",
                () -> conn.execParams("SELECT $1", null, new byte[][] {{'a', 0, 'b'}}, null));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void nulInABinaryParameterReachesTheServer(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = conn.execParams("SELECT $1::text", null,
                new byte[][] {{'a', 0, 'b'}}, new int[] {1});
            assertEquals(ExecStatus.FATAL_ERROR, result.status());
            assertEquals("22021", result.sqlState());
            assertEquals("invalid byte sequence for encoding \"UTF8\": 0x00",
                result.errorField(DiagField.MESSAGE_PRIMARY));
            assertEquals("unnamed portal parameter $1", result.errorField(DiagField.CONTEXT));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void argumentChecks(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            byte[][] oneValue = {utf8("1")};
            assertBadArgument("got 2 parameter types for 1 values",
                () -> conn.execParams("SELECT $1", new int[] {1, 2}, oneValue, null));
            assertBadArgument("got 2 parameter formats for 1 values",
                () -> conn.execParams("SELECT $1", null, oneValue, new int[] {0, 0}));
            assertBadArgument("parameter $1 has format 2 (0 or 1 expected)",
                () -> conn.execParams("SELECT $1", null, oneValue, new int[] {2}));
            byte[][] tooManyValues = new byte[65_536][];
            Arrays.fill(tooManyValues, utf8("1"));
            assertBadArgument("too many parameters: 65536 (the limit is 65535)",
                () -> conn.execParams("SELECT $1", null, tooManyValues, null));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void largeParameter(TestDatabase db) throws PqException {
        byte[] value = new byte[10_485_760];
        for (int i = 0; i < value.length; i++) {
            value[i] = (byte) ('a' + i % 26);
        }
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = conn.execParams("SELECT length($1::text), md5($1::text), $1::text",
                null, new byte[][] {value}, null);
            assertEquals("10485760", result.string(0, 0));
            assertEquals("d3344b5243db57263ef171b989c41be4", result.string(0, 1));
            assertArrayEquals(value, result.bytes(0, 2));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void manyParameters(TestDatabase db) throws PqException {
        byte[][] values = new byte[1_000][];
        for (int i = 0; i < values.length; i++) {
            values[i] = utf8(Integer.toString(i));
        }
        StringBuilder sql = new StringBuilder("SELECT $1::int4 + $1000::int4");
        for (int parameter = 2; parameter <= 999; parameter++) {
            sql.append(", $").append(parameter).append("::int4");
        }
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = conn.execParams(sql.toString(), null, values, null);
            assertEquals(ExecStatus.TUPLES_OK, result.status());
            assertEquals(999, result.columnCount());
            assertEquals("999", result.string(0, 0));
            assertEquals("998", result.string(0, 998));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void parameterCountMismatchIsAResult(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            PqResult result = conn.execParams("SELECT 1", null, new byte[65_535][], null);
            assertEquals(ExecStatus.FATAL_ERROR, result.status());
            assertEquals("08P01", result.sqlState());
            assertEquals("bind message supplies 65535 parameters, but prepared statement \"\" "
                    + "requires 0", result.errorField(DiagField.MESSAGE_PRIMARY));

            PqResult recovered = conn.execParams("SELECT 1", null, new byte[0][], null);
            assertEquals(ExecStatus.TUPLES_OK, recovered.status());
            assertEquals("1", recovered.string(0, 0));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void paramsOwnership(TestDatabase db) throws IOException {
        ParamsFaultFixture.verify(ParamsFaultFixture.run(Probe.class, db.conninfo()));
    }

    /** Child entry point for the PARAMS ownership proof. */
    public static final class Probe {
        private Probe() {
        }

        /**
         * Runs the fixture through the checked connection API.
         *
         * @param args the one-shot database lease path supplied by the fixture
         * @throws IOException if the lease cannot be consumed
         * @throws PqException if the checked proof cannot complete
         */
        public static void main(String[] args) throws IOException, PqException {
            ParamsFaultFixture.probe(args, PqConnection::execParams);
        }
    }

    private static byte[] utf8(String value) {
        return value.getBytes(UTF_8);
    }

    private static void assertBadArgument(String message, Executable call) {
        PqException failure = assertThrows(PqException.class, call);
        assertEquals(6, failure.kind());
        assertEquals(message, failure.getMessage());
    }
}
