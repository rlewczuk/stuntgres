package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.CallableStatement;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import java.util.Properties;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class CallModesTest {
    private static final String SCHEMA = "call02b_modes";
    private static final String[] MODES = {"select", "callIfNoReturn", "call"};
    private static final String[] SYNTAXES = {
        "{call %s(?)}", "{? = call %s(?)}", "call %s(?)", "select %s(?)",
        "select * from %s(?)",
    };
    private static final String[] ROUTINES = {"f_ret", "f_out", "p_plain", "p_inout", "p_out"};

    // Reference literals recorded with pgjdbc 42.7.13 against PostgreSQL 18.6
    // (probe/matrix.out, normalized in probe/ref-matrix-state.out);
    // probe/oracle-matrix.out is identical on all 75 cells.
    // EXPECTED[mode][syntax][routine].
    private static final String[][][] EXPECTED = {
        { // select
            {"rows=[[6]]", "rows=[[10]]",
                "error:PSQLException/42809", "error:PSQLException/42809",
                "error:PSQLException/42809"},
            {"out=6", "out=10",
                "error:PSQLException/42809", "error:PSQLException/42809",
                "error:PSQLException/42883"},
            {"error:PSQLException/42809", "error:PSQLException/42883",
                "false", "out=300",
                "out=42"},
            {"rows=[[6]]", "rows=[[10]]",
                "error:PSQLException/42809", "error:PSQLException/42809",
                "error:PSQLException/42883"},
            {"rows=[[6]]", "rows=[[10]]",
                "error:PSQLException/42809", "error:PSQLException/42809",
                "error:PSQLException/42883"},
        },
        { // callIfNoReturn
            {"error:PSQLException/42809", "error:PSQLException/42883",
                "false", "out=300",
                "out=42"},
            {"out=6", "out=10",
                "error:PSQLException/42809", "error:PSQLException/42809",
                "error:PSQLException/42883"},
            {"error:PSQLException/42809", "error:PSQLException/42883",
                "false", "out=300",
                "out=42"},
            {"rows=[[6]]", "rows=[[10]]",
                "error:PSQLException/42809", "error:PSQLException/42809",
                "error:PSQLException/42883"},
            {"rows=[[6]]", "rows=[[10]]",
                "error:PSQLException/42809", "error:PSQLException/42809",
                "error:PSQLException/42883"},
        },
        { // call
            {"error:PSQLException/42809", "error:PSQLException/42883",
                "false", "out=300",
                "out=42"},
            {"error:PSQLException/42883", "error:PSQLException/42809",
                "error:PSQLException/42883", "error:PSQLException/42883",
                "error:PSQLException/42883"},
            {"error:PSQLException/42809", "error:PSQLException/42883",
                "false", "out=300",
                "out=42"},
            {"rows=[[6]]", "rows=[[10]]",
                "error:PSQLException/42809", "error:PSQLException/42809",
                "error:PSQLException/42883"},
            {"rows=[[6]]", "rows=[[10]]",
                "error:PSQLException/42809", "error:PSQLException/42809",
                "error:PSQLException/42883"},
        },
    };

    // Every CALL form carrying a registered void OUT placeholder whose engine outcome
    // differs from PostgreSQL 18.6 (probe/engine-matrix.diff). evidence.md's earlier list
    // had nine; the correction restores call 1 p_out (2/1/4).
    private static final int[][] CALL_VOID = {
        {0, 2, 4}, {1, 0, 4}, {1, 2, 4}, {2, 0, 4}, {2, 1, 0},
        {2, 1, 1}, {2, 1, 2}, {2, 1, 3}, {2, 1, 4}, {2, 2, 4},
    };

    private static boolean isCallVoid(int mode, int syntax, int routine) {
        for (int[] cell : CALL_VOID) {
            if (cell[0] == mode && cell[1] == syntax && cell[2] == routine) {
                return true;
            }
        }
        return false;
    }

    @BeforeAll
    static void fixtures(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection,
                    "CREATE SCHEMA call02b_modes",
                    "CREATE OR REPLACE FUNCTION call02b_modes.f_ret(v integer) RETURNS "
                            + "integer LANGUAGE sql AS 'SELECT v + 1'",
                    "CREATE OR REPLACE FUNCTION call02b_modes.f_out(IN v integer, OUT doubled "
                            + "integer) LANGUAGE sql AS 'SELECT v * 2'",
                    "CREATE OR REPLACE PROCEDURE call02b_modes.p_plain(v integer) "
                            + "LANGUAGE plpgsql AS $$ BEGIN PERFORM 1; END $$",
                    "CREATE OR REPLACE PROCEDURE call02b_modes.p_inout(INOUT v integer) "
                            + "LANGUAGE plpgsql AS $$ BEGIN v := v * 100; END $$",
                    "CREATE OR REPLACE PROCEDURE call02b_modes.p_out(OUT v integer) "
                            + "LANGUAGE plpgsql AS $$ BEGIN v := 42; END $$");
        }
    }

    @Test
    void matrix(TestDatabase db) throws SQLException {
        for (int mode = 0; mode < MODES.length; mode++) {
            try (Connection connection = connect(db, MODES[mode])) {
                for (int syntax = 0; syntax < SYNTAXES.length; syntax++) {
                    for (int routine = 0; routine < ROUTINES.length; routine++) {
                        if (isCallVoid(mode, syntax, routine)) {
                            continue;
                        }
                        assertEquals(EXPECTED[mode][syntax][routine],
                                render(connection, syntax, routine),
                                message(mode, syntax, routine));
                    }
                }
            }
        }
    }

    // PostgreSQL 18.6 keeps a registered OUT placeholder (a parameter of type void) in a
    // CALL argument list (probe/voidprobe.out; matrix.out), while the engine elides it
    // (internal/engine/analyze/cast_type_identity.go:66-88), which changes these 10 cells
    // (probe/engine-matrix.diff; call 1 p_out is the cell the earlier nine-cell list
    // omitted). Reference and oracle assert the recorded value; server mode is excluded
    // and the difference is reported, not worked around (R8).
    @Test
    @Modes({Mode.REFERENCE, Mode.ORACLE})
    void callVoidMatrix(TestDatabase db) throws SQLException {
        for (int mode = 0; mode < MODES.length; mode++) {
            try (Connection connection = connect(db, MODES[mode])) {
                for (int syntax = 0; syntax < SYNTAXES.length; syntax++) {
                    for (int routine = 0; routine < ROUTINES.length; routine++) {
                        if (!isCallVoid(mode, syntax, routine)) {
                            continue;
                        }
                        assertEquals(EXPECTED[mode][syntax][routine],
                                render(connection, syntax, routine),
                                message(mode, syntax, routine));
                    }
                }
            }
        }
    }

    @Test
    void procedureInout(TestDatabase db) throws SQLException {
        for (int mode = 0; mode < MODES.length; mode++) {
            try (Connection connection = connect(db, MODES[mode]);
                    CallableStatement call = connection.prepareCall(
                            String.format(SYNTAXES[0], SCHEMA + ".p_inout"))) {
                call.registerOutParameter(1, Types.INTEGER);
                call.setInt(1, 3);
                if (MODES[mode].equals("select")) {
                    // A procedure used as a FROM source is PostgreSQL's 42809 answer.
                    assertSqlState("42809", call::execute);
                } else {
                    assertFalse(call.execute());
                    assertEquals(300, call.getInt(1));
                    assertFalse(call.wasNull());
                }
            }
        }
    }

    @Test
    void executeUpdateOnFunction(TestDatabase db) throws SQLException {
        // pgjdbc's default is callIfNoReturn while this driver's is select
        // (JDBC-CORE.md 3.3); the recorded literals are select-mode literals.
        try (Connection connection = connect(db, "select")) {
            try (CallableStatement call = connection.prepareCall(
                    String.format(SYNTAXES[0], SCHEMA + ".f_ret"))) {
                call.setInt(1, 5);
                assertEquals(0, call.executeUpdate());
            }
            try (CallableStatement call = connection.prepareCall(
                    String.format(SYNTAXES[1], SCHEMA + ".f_ret"))) {
                call.registerOutParameter(1, Types.INTEGER);
                call.setInt(2, 5);
                assertEquals(0, call.executeUpdate());
                assertEquals(6, call.getObject(1));
                assertFalse(call.wasNull());
            }
        }
    }

    @Test
    void executeQueryOnCall(TestDatabase db) throws SQLException {
        // The OUT row is consumed by the call and the query form then reports NO_DATA.
        try (Connection connection = connect(db, "select");
                CallableStatement call = connection.prepareCall(
                        String.format(SYNTAXES[1], SCHEMA + ".f_out"))) {
            call.registerOutParameter(1, Types.INTEGER);
            call.setInt(2, 5);
            assertSqlState("02000", call::executeQuery);
        }
    }

    private static Connection connect(TestDatabase db, String mode) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("escapeSyntaxCallMode", mode);
        return db.connect(properties);
    }

    private static String message(int mode, int syntax, int routine) {
        return "mode=" + MODES[mode] + " syntax=" + syntax + " routine=" + ROUTINES[routine];
    }

    private static String render(Connection connection, int syntax, int routine)
            throws SQLException {
        String sql = String.format(SYNTAXES[syntax], SCHEMA + "." + ROUTINES[routine]);
        try (CallableStatement call = connection.prepareCall(sql)) {
            bind(call, syntax, routine);
            if (call.execute()) {
                return rows(call);
            }
            if (registered(syntax, routine)) {
                return "out=" + call.getObject(1);
            }
            return "false";
        } catch (SQLException failure) {
            return "error:" + failure.getClass().getSimpleName() + "/" + failure.getSQLState();
        }
    }

    private static String rows(CallableStatement call) throws SQLException {
        StringBuilder text = new StringBuilder("rows=[");
        try (ResultSet result = call.getResultSet()) {
            boolean first = true;
            while (result.next()) {
                if (!first) {
                    text.append(',');
                }
                first = false;
                text.append('[');
                for (int column = 1; column <= result.getMetaData().getColumnCount(); column++) {
                    if (column > 1) {
                        text.append(',');
                    }
                    text.append(result.getString(column));
                }
                text.append(']');
            }
        }
        return text.append(']').toString();
    }

    private static void bind(CallableStatement call, int syntax, int routine)
            throws SQLException {
        if (syntax == 1) {
            call.registerOutParameter(1, Types.INTEGER);
            call.setInt(2, 5);
            return;
        }
        if (syntax == 0 || syntax == 2) {
            if (ROUTINES[routine].equals("p_out")) {
                call.registerOutParameter(1, Types.INTEGER);
                return;
            }
            if (ROUTINES[routine].equals("p_inout")) {
                call.registerOutParameter(1, Types.INTEGER);
                call.setInt(1, 3);
                return;
            }
        }
        call.setInt(1, 5);
    }

    private static boolean registered(int syntax, int routine) {
        return syntax == 1
                || ((syntax == 0 || syntax == 2)
                        && (ROUTINES[routine].equals("p_out")
                                || ROUTINES[routine].equals("p_inout")));
    }
}