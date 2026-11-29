package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.CallableStatement;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.TestData;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class PrepareCallTest {
    private static final String[] FORMS = {
        "{call f(?)}", "{? = call f(?)}", "{?= call f()}", "call p(?)", "select f(?)",
    };
    private static final int INVALID = 9999;

    @Test
    void forms(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            for (String sql : FORMS) {
                try (CallableStatement call = connection.prepareCall(sql)) {
                    assertInstanceOf(PreparedStatement.class, call, sql);
                }
            }
        }
    }

    @Test
    void malformed(TestDatabase db) throws SQLException {
        List<String> texts = new ArrayList<>();
        for (String[] row : TestData.rows("sql-call.tsv")) {
            // scs=on; pgjdbc 42.7.13 processes JDBC escapes before its call parser, so it
            // expands call-20/call-21's nested {fn}/{d} escapes and rejects call-53's
            // unterminated string with SQLState 42601; a @ReferenceToo test cannot compare
            // those three with CallEscape's 2F003 (covered by CallEscapeTest instead).
            if (row[1].equals("on") && row[4].equals("!2F003") && !row[0].equals("call-20")
                    && !row[0].equals("call-21") && !row[0].equals("call-53")) {
                texts.add(TestData.unescape(row[3]));
            }
        }
        List<String> distinct = new ArrayList<>(new LinkedHashSet<>(texts));
        assertEquals(14, distinct.size(), "distinct malformed call texts");
        try (Connection connection = db.connect()) {
            for (String sql : distinct) {
                assertSqlState("2F003", () -> connection.prepareCall(sql));
            }
        }
    }

    @Test
    void closedConnection(TestDatabase db) throws SQLException {
        try (Connection resource = db.connect()) {
            Connection connection = resource;
            connection.close();
            assertSqlState("08003", () -> connection.prepareCall("{call f()}"));
            assertSqlState("08003", () -> connection.prepareCall("{call f()}",
                    ResultSet.TYPE_FORWARD_ONLY, ResultSet.CONCUR_READ_ONLY));
            assertSqlState("08003", () -> connection.prepareCall("{call f()}",
                    ResultSet.TYPE_FORWARD_ONLY, ResultSet.CONCUR_READ_ONLY,
                    ResultSet.CLOSE_CURSORS_AT_COMMIT));
        }
    }

    @Test
    void typeAndConcurrency(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            try (CallableStatement call = connection.prepareCall("{call f()}",
                    ResultSet.TYPE_SCROLL_INSENSITIVE, ResultSet.CONCUR_UPDATABLE,
                    ResultSet.HOLD_CURSORS_OVER_COMMIT)) {
                assertEquals(ResultSet.TYPE_SCROLL_INSENSITIVE, call.getResultSetType());
                assertEquals(ResultSet.CONCUR_UPDATABLE, call.getResultSetConcurrency());
                assertEquals(ResultSet.HOLD_CURSORS_OVER_COMMIT, call.getResultSetHoldability());
            }
            try (CallableStatement call = connection.prepareCall("{call f()}")) {
                assertEquals(ResultSet.TYPE_FORWARD_ONLY, call.getResultSetType());
                assertEquals(ResultSet.CONCUR_READ_ONLY, call.getResultSetConcurrency());
                assertEquals(connection.getHoldability(), call.getResultSetHoldability());
            }
            assertSqlState("22023", () -> connection.prepareCall("{call f()}", INVALID,
                    ResultSet.CONCUR_READ_ONLY));
            assertSqlState("22023", () -> connection.prepareCall("{call f()}",
                    ResultSet.TYPE_FORWARD_ONLY, INVALID));
            assertSqlState("22023", () -> connection.prepareCall("{call f()}",
                    ResultSet.TYPE_FORWARD_ONLY, ResultSet.CONCUR_READ_ONLY, INVALID));
        }
    }

    @Test
    void poolable(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                CallableStatement call = connection.prepareCall("{call f()}")) {
            assertTrue(call.isPoolable());
        }
    }
}