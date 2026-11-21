package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrowsExactly;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

@UnitTest
class CallEscapeTest {
    private static CallEscape.Mode mode(String name) {
        return name.equals("select") ? CallEscape.Mode.SELECT
                : name.equals("call") ? CallEscape.Mode.CALL : CallEscape.Mode.CALL_IF_NO_RETURN;
    }

    @Test
    void recordedCalls() {
        List<String> failures = new ArrayList<>();
        int count = 0;
        for (String[] row : TestData.rows("sql-call.tsv")) {
            String got;
            try {
                CallEscape call = CallEscape.parse(TestData.unescape(row[3]), row[1].equals("on"),
                        mode(row[2]));
                got = TestData.escape(call.sql()) + "\t" + call.isFunction();
            } catch (SQLException e) {
                assertEquals(PSQLException.class, e.getClass());
                got = "!" + e.getSQLState() + "\t-";
            }
            count++;
            if (!got.equals(row[4] + "\t" + row[5]) && failures.size() < 20) {
                failures.add(row[0] + " " + row[2] + " " + row[3] + ": expected " + row[4] + " "
                        + row[5] + " but was " + got);
            }
        }
        assertEquals(360, count, "sql-call.tsv");
        assertEquals("", String.join("\n", failures));
    }

    @Test
    void forms() throws SQLException {
        CallEscape call = CallEscape.parse("{? = call f(?, ?)}", true,
                CallEscape.Mode.CALL_IF_NO_RETURN);
        assertEquals("select * from f(?,?, ?) as result", call.sql());
        assertTrue(call.isFunction());
        assertEquals("call f(?, ?)",
                CallEscape.parse("{call f(?, ?)}", true, CallEscape.Mode.CALL_IF_NO_RETURN).sql());
        assertEquals("select * from f(?, ?) as result",
                CallEscape.parse("{call f(?, ?)}", true, CallEscape.Mode.SELECT).sql());
        assertEquals("call f(?)",
                CallEscape.parse("{? = call f}", true, CallEscape.Mode.CALL).sql());
        assertEquals("call f()",
                CallEscape.parse(" {call f} -- c", true, CallEscape.Mode.CALL).sql());
        CallEscape plain = CallEscape.parse("call f(?)", true, CallEscape.Mode.CALL);
        assertEquals("call f(?)", plain.sql());
        assertTrue(plain.isFunction());
        assertFalse(CallEscape.parse("SELECT f(?)", true, CallEscape.Mode.CALL).isFunction());
        SQLException e = assertThrowsExactly(PSQLException.class,
                () -> CallEscape.parse("{call f(?)} x", true, CallEscape.Mode.CALL));
        assertEquals("2F003", e.getSQLState());
        assertEquals("The call escape is malformed at offset 12.", e.getMessage());
    }

    @Test
    void terminalQuotedBackslash() {
        SQLException e = assertThrowsExactly(PSQLException.class,
                () -> CallEscape.parse("{call f('\\", false, CallEscape.Mode.CALL));
        assertEquals("2F003", e.getSQLState());
    }

    @Test
    void parameterNumbering() throws SQLException {
        CallEscape call = CallEscape.parse("{? = call f(?, ?)}", true,
                CallEscape.Mode.CALL_IF_NO_RETURN);
        List<NativeStatement> parsed = NativeSql.parse(call.sql(), true, true, new String[0], true);
        assertEquals(1, parsed.size());
        assertEquals("select * from f($1,$2, $3) as result", parsed.get(0).sql());
        assertEquals(3, parsed.get(0).parameterCount());
    }
}
