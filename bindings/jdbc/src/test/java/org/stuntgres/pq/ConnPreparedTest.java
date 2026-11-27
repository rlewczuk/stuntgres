package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

import java.io.IOException;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.RequiresFeature;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER})
class ConnPreparedTest {
    @Test
    @RequiresFeature(Feature.CLOSE_PREPARED)
    void prepareDescribeExecuteClose(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            populate(conn);
            PqResult prepared = conn.prepare("s1", "SELECT $1::int4 AS a, $2 AS b, x FROM t "
                + "WHERE x > $1", new int[] {0, 25});
            assertEquals(ExecStatus.COMMAND_OK, prepared.status());
            assertEquals("", prepared.commandStatus());

            PqResult described = conn.describePrepared("s1");
            assertEquals(ExecStatus.COMMAND_OK, described.status());
            assertEquals(0, described.rowCount());
            assertEquals(3, described.columnCount());
            assertEquals("a", described.fieldName(0));
            assertEquals("b", described.fieldName(1));
            assertEquals("x", described.fieldName(2));
            assertEquals(23, described.typeOid(0));
            assertEquals(25, described.typeOid(1));
            assertEquals(23, described.typeOid(2));
            assertEquals(1, described.tableColumn(2));
            assertEquals(2, described.parameterCount());
            assertEquals(23, described.parameterType(0));
            assertEquals(25, described.parameterType(1));

            byte[][] values = {utf8("1"), utf8("b")};
            PqResult executed = conn.execPrepared("s1", values, null);
            assertEquals(ExecStatus.TUPLES_OK, executed.status());
            assertEquals("SELECT 1", executed.commandStatus());
            assertEquals(1, executed.rowCount());
            assertEquals(3, executed.columnCount());
            assertEquals("1", executed.string(0, 0));
            assertEquals("b", executed.string(0, 1));
            assertEquals("2", executed.string(0, 2));

            assertEquals(ExecStatus.COMMAND_OK, conn.closePrepared("s1").status());
            assertError(conn.execPrepared("s1", values, null), "26000",
                "prepared statement \"s1\" does not exist");
        }
    }

    @Test
    @RequiresFeature(Feature.CLOSE_PREPARED)
    void closeUnknownIsNotAnError(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            populate(conn);
            assertEquals(ExecStatus.COMMAND_OK, conn.closePrepared("never_existed").status());
            assertError(conn.describePrepared("never_existed"), "26000",
                "prepared statement \"never_existed\" does not exist");
        }
    }

    @Test
    void unnamedStatement(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            populate(conn);
            assertEquals(ExecStatus.COMMAND_OK,
                conn.prepare("", "SELECT $1::int4 * 2", null).status());
            assertScalar("42", conn.execPrepared("", new byte[][] {utf8("21")}, null));
        }
    }

    @Test
    void prepareErrorIsAResult(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            populate(conn);
            PqResult result = conn.prepare("bad", "SELEC 1", null);
            assertEquals(ExecStatus.FATAL_ERROR, result.status());
            assertEquals("42601", result.sqlState());
        }
    }

    @Test
    void duplicateName(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            populate(conn);
            assertEquals(ExecStatus.COMMAND_OK, conn.prepare("s2", "SELECT 1", null).status());
            assertError(conn.prepare("s2", "SELECT 1", null), "42P05",
                "prepared statement \"s2\" already exists");
        }
    }

    @Test
    void binaryParameter(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            populate(conn);
            assertEquals(ExecStatus.COMMAND_OK,
                conn.prepare("s3", "SELECT $1::int4 + 1", new int[] {23}).status());
            assertScalar("257", conn.execPrepared("s3", new byte[][] {{0, 0, 1, 0}},
                new int[] {1}));
        }
    }

    @Test
    void argumentChecks(TestDatabase db) throws PqException {
        try (var conn = PqConnection.connect(db.conninfo())) {
            populate(conn);
            PqException nameError = assertThrows(PqException.class,
                () -> conn.prepare("bad\0name", "SELECT 1", null));
            assertEquals(PqException.BAD_ARGUMENT, nameError.kind());
            assertEquals("the statement name contains a NUL character", nameError.getMessage());

            assertEquals(ExecStatus.COMMAND_OK,
                conn.prepare("s4", "SELECT $1::text", null).status());
            PqException valueError = assertThrows(PqException.class,
                () -> conn.execPrepared("s4", new byte[][] {utf8("bad\0value")}, null));
            assertEquals(PqException.BAD_ARGUMENT, valueError.kind());
            assertEquals("parameter $1 contains a NUL character", valueError.getMessage());
        }
    }

    @Test
    @RequiresFeature(Feature.CLOSE_PREPARED)
    void preparedOwnership(TestDatabase db) throws IOException {
        PreparedFaultFixture.verify(PreparedFaultFixture.run(Probe.class, db.conninfo()));
    }

    /** Child entry point for the PREPARED ownership proof. */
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
            PreparedFaultFixture.probe(args, PqConnection::prepare, PqConnection::execPrepared,
                PqConnection::describePrepared, PqConnection::closePrepared);
        }
    }

    private static void populate(PqConnection conn) throws PqException {
        assertEquals(ExecStatus.COMMAND_OK,
            conn.exec("CREATE TEMP TABLE t (x int4, y text)").status());
        assertEquals(ExecStatus.COMMAND_OK,
            conn.exec("INSERT INTO t VALUES (1, 'one'), (2, NULL)").status());
    }

    private static void assertScalar(String expected, PqResult result) {
        assertEquals(ExecStatus.TUPLES_OK, result.status());
        assertEquals(1, result.rowCount());
        assertEquals(1, result.columnCount());
        assertEquals(expected, result.string(0, 0));
    }

    private static void assertError(PqResult result, String state, String message) {
        assertEquals(ExecStatus.FATAL_ERROR, result.status());
        assertEquals(state, result.sqlState());
        assertEquals(message, result.errorField(DiagField.MESSAGE_PRIMARY));
    }

    private static byte[] utf8(String text) {
        return text.getBytes(UTF_8);
    }
}
