package org.stuntgres.jdbc;

import static java.sql.ResultSet.CLOSE_CURSORS_AT_COMMIT;
import static java.sql.ResultSet.CONCUR_READ_ONLY;
import static java.sql.ResultSet.CONCUR_UPDATABLE;
import static java.sql.ResultSet.HOLD_CURSORS_OVER_COMMIT;
import static java.sql.ResultSet.TYPE_FORWARD_ONLY;
import static java.sql.ResultSet.TYPE_SCROLL_INSENSITIVE;
import static java.sql.ResultSet.TYPE_SCROLL_SENSITIVE;
import static java.sql.Statement.NO_GENERATED_KEYS;
import static java.sql.Statement.RETURN_GENERATED_KEYS;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@ReferenceToo
class ConnFactoriesTest {
    private static final String SELECT = "SELECT 1";
    private static final int INVALID = 9999;

    @Test
    void createsStatements(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            assertEquals(CLOSE_CURSORS_AT_COMMIT, conn.getHoldability());
            assertOpen(conn.createStatement());
            assertOpen(conn.createStatement(TYPE_SCROLL_INSENSITIVE, CONCUR_READ_ONLY));
            assertOpen(conn.createStatement(TYPE_FORWARD_ONLY, CONCUR_READ_ONLY,
                    HOLD_CURSORS_OVER_COMMIT));
            assertEquals(CLOSE_CURSORS_AT_COMMIT, conn.getHoldability());

            conn.setHoldability(HOLD_CURSORS_OVER_COMMIT);
            assertOpen(conn.createStatement());
            assertOpen(conn.createStatement(TYPE_SCROLL_INSENSITIVE, CONCUR_READ_ONLY));
            assertOpen(conn.createStatement(TYPE_FORWARD_ONLY, CONCUR_READ_ONLY,
                    CLOSE_CURSORS_AT_COMMIT));
            assertEquals(HOLD_CURSORS_OVER_COMMIT, conn.getHoldability());
        }
    }

    @Test
    void preparesStatements(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            assertEquals(CLOSE_CURSORS_AT_COMMIT, conn.getHoldability());
            assertPreparedForms(conn, SELECT, HOLD_CURSORS_OVER_COMMIT);
            assertEquals(CLOSE_CURSORS_AT_COMMIT, conn.getHoldability());

            conn.setHoldability(HOLD_CURSORS_OVER_COMMIT);
            assertPreparedForms(conn, SELECT, CLOSE_CURSORS_AT_COMMIT);
            assertEquals(HOLD_CURSORS_OVER_COMMIT, conn.getHoldability());

            // The fixture has no such table: a server prepare or execution would fail.
            assertPreparedForms(conn, "SELECT * FROM jdbc_factory_missing_table",
                    CLOSE_CURSORS_AT_COMMIT);
        }
    }

    @Test
    void generatedKeysConstant(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect();
                PreparedStatement plain = conn.prepareStatement("SELECT 1");
                PreparedStatement odd = conn.prepareStatement("SELECT 1", 7)) {
            assertIndependentOpenStatements(plain, odd);
            assertOpen(conn.prepareStatement(SELECT, NO_GENERATED_KEYS));
        }
    }

    @Test
    void columnIndexes(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            assertPsqlState("0A000", () -> conn.prepareStatement(SELECT, new int[] {1}));
            assertPsqlState("0A000", () -> conn.prepareStatement("SELECT 1", (int[]) null));
            assertOpen(conn.prepareStatement(SELECT, new int[0]));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void columnIndexDiagnostic(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            var rejected = assertSqlState(PSQLException.class, "0A000",
                    () -> conn.prepareStatement(SELECT, (int[]) null));
            assertEquals("Returning generated keys by column index is not supported.",
                    rejected.getMessage());
        }
    }

    @Test
    void columnNames(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            assertOpen(conn.prepareStatement(SELECT, new String[0]));
            assertOpen(conn.prepareStatement(SELECT, (String[]) null));
        }
    }

    @Test
    void argumentValidation(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            conn.setHoldability(HOLD_CURSORS_OVER_COMMIT);
            assertPsqlState("22023", () -> conn.createStatement(INVALID, CONCUR_READ_ONLY));
            assertPsqlState("22023", () -> conn.createStatement(TYPE_FORWARD_ONLY, INVALID));
            assertPsqlState("22023", () -> conn.createStatement(TYPE_FORWARD_ONLY,
                    CONCUR_READ_ONLY, INVALID));
            assertEquals(HOLD_CURSORS_OVER_COMMIT, conn.getHoldability());
        }
    }

    @Test
    void sensitiveAndUpdatableAreAccepted(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            assertOpen(conn.createStatement(TYPE_SCROLL_SENSITIVE, CONCUR_UPDATABLE));
        }
    }

    @Test
    void closedConnection(TestDatabase db) throws SQLException {
        try (Connection resource = db.connect()) {
            Connection conn = resource;
            conn.close();
            assertSqlState("08003", conn::createStatement);
            assertSqlState("08003", () -> conn.createStatement(INVALID, CONCUR_READ_ONLY));
            assertSqlState("08003", () -> conn.createStatement(TYPE_FORWARD_ONLY,
                    CONCUR_READ_ONLY, INVALID));
            assertSqlState("08003", () -> conn.prepareStatement(SELECT));
            assertSqlState("08003",
                    () -> conn.prepareStatement(SELECT, TYPE_FORWARD_ONLY, INVALID));
            assertSqlState("08003", () -> conn.prepareStatement(SELECT, TYPE_FORWARD_ONLY,
                    CONCUR_READ_ONLY, INVALID));
            assertSqlState("08003", () -> conn.prepareStatement(SELECT, 7));
            assertSqlState("08003", () -> conn.prepareStatement(SELECT, RETURN_GENERATED_KEYS));
            assertSqlState("08003", () -> conn.prepareStatement(SELECT, (int[]) null));
            assertSqlState("08003", () -> conn.prepareStatement(SELECT, new int[] {1}));
            assertSqlState("08003", () -> conn.prepareStatement(SELECT, new String[] {"id"}));
        }
    }

    private static void assertPreparedForms(Connection conn, String sql, int explicitHoldability)
            throws SQLException {
        assertOpen(conn.prepareStatement(sql));
        assertOpen(conn.prepareStatement(sql, TYPE_SCROLL_INSENSITIVE, CONCUR_READ_ONLY));
        assertOpen(conn.prepareStatement(sql, TYPE_FORWARD_ONLY, CONCUR_READ_ONLY,
                explicitHoldability));
        assertOpen(conn.prepareStatement(sql, RETURN_GENERATED_KEYS));
        assertOpen(conn.prepareStatement(sql, new int[0]));
        assertOpen(conn.prepareStatement(sql, new String[] {"id"}));
    }

    private static void assertOpen(Statement statement) throws SQLException {
        try (statement) {
            assertNotNull(statement);
            assertFalse(statement.isClosed());
        }
    }

    private static void assertIndependentOpenStatements(Statement plain, Statement odd)
            throws SQLException {
        assertNotNull(plain);
        assertNotNull(odd);
        assertFalse(plain.isClosed());
        assertFalse(odd.isClosed());
        odd.close();
        assertTrue(odd.isClosed());
        assertFalse(plain.isClosed());
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}
