package org.stuntgres.core;

import static java.sql.Statement.RETURN_GENERATED_KEYS;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/**
 * Round trip of statement text (JDBC-CORE §12, part TYPE-95): the escape processing of
 * {@code Connection.nativeSQL} for every {@code sql-escapes.tsv} row with
 * standard_conforming_strings on, and the multi-statement strings with parameters and
 * generated keys of the {@code split} and {@code returning} groups of
 * {@code sql-statements.tsv}. The expected texts, SQLStates, result shapes and key flags
 * were recorded once with pgjdbc 42.7.13 against PostgreSQL 18.6 (rule R11); the fixed
 * schema is {@code CREATE TABLE t (id serial PRIMARY KEY, a int, b text)}. {@code Repr}
 * and {@code Matrix.expected} are not used: the recorded cells of these tables are plain
 * text, SQLStates and flags, not the getter cells {@code Matrix.expected} projects
 * (JDBC-TYPES §7.1).
 */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class SqlRoundTripTest {
    private static final int MAX_FAILURES = 50;

    // Outcome tables recorded through pgjdbc 42.7.13 against PostgreSQL 18.6 (rule R11):
    // the 23 split ids below have 42 outcomes and the 35 returning ids have 40. The UCn
    // tokens show the recorded update counts; only whether a result is a result set is
    // asserted, because counts depend on the table state.
    private static final String[][] SPLIT_CASES = {
        {"split-01", "RS,RS"},
        {"split-02", "RS,RS"},
        {"split-03", "RS,RS"},
        {"split-04", "RS"},
        {"split-05", "RS"},
        {"split-06", "RS"},
        {"split-10", "RS,RS"},
        {"split-11", "RS,RS"},
        {"split-12", "RS,RS"},
        {"split-13", "RS,RS"},
        {"split-14", "RS,RS"},
        {"split-15", "RS,RS"},
        {"split-19", "RS,UC0"},
        {"split-20", "RS,UC0"},
        {"split-21", "RS,RS"},
        {"split-22", "RS"},
        {"split-23", "RS"},
        {"split-25", "RS,RS,RS"},
        {"split-26", "UC1,RS"},
        {"split-33", "RS,RS"},
        {"split-38", "RS,RS,RS"},
        {"split-39", "RS"},
        {"split-40", "RS,RS"},
    };

    // The returning group of the same recording (rule R11), 35 ids and 40 outcomes.
    private static final String[][] RETURNING_CASES = {
        {"returning-01", "RS"},
        {"returning-02", "RS"},
        {"returning-03", "RS"},
        {"returning-04", "RS"},
        {"returning-05", "RS"},
        {"returning-06", "RS"},
        {"returning-07", "RS"},
        {"returning-08", "UC1"},
        {"returning-09", "UC1"},
        {"returning-10", "UC1"},
        {"returning-11", "UC1"},
        {"returning-12", "UC1"},
        {"returning-13", "RS"},
        {"returning-14", "UC1"},
        {"returning-15", "UC1"},
        {"returning-16", "UC1"},
        {"returning-17", "RS"},
        {"returning-18", "RS"},
        {"returning-19", "UC0"},
        {"returning-20", "RS"},
        {"returning-21", "UC1"},
        {"returning-22", "UC2"},
        {"returning-23", "UC1"},
        {"returning-24", "UC0"},
        {"returning-25", "UC0"},
        {"returning-26", "UC1,UC1"},
        {"returning-27", "RS,UC1"},
        {"returning-28", "UC1,RS"},
        {"returning-29", "UC1"},
        {"returning-30", "UC1"},
        {"returning-31", "UC1,UC0"},
        {"returning-32", "RS,UC1"},
        {"returning-35", "RS"},
        {"returning-36", "UC1"},
        {"returning-40", "UC1"},
    };

    // 24 single-statement returning ids whose gkall first-statement RETURNING flag equals
    // whether getGeneratedKeys() has a row: 23 true and returning-18 false (rule R11).
    private static final String[] KEY_IDS = {
        "returning-01", "returning-02", "returning-03", "returning-04", "returning-05",
        "returning-08", "returning-09", "returning-10", "returning-11", "returning-12",
        "returning-13", "returning-14", "returning-15", "returning-17", "returning-18",
        "returning-20", "returning-21", "returning-22", "returning-23", "returning-29",
        "returning-30", "returning-35", "returning-36", "returning-40",
    };

    // Omitted ids (plan §5): split-07/08/09 (recorded count 0 but pgjdbc exposes one UC0),
    // split-16/17/18/41 and 27/29 (server 42601), split-24 (transaction control),
    // split-28/30..37 (persistent functions, tables or a rule; 33 is kept) and split-42
    // (?? jsonb operator), returning-33 (CREATE TABLE r1), 34 (MERGE), 37 (42601), 38
    // (MOVE needs a cursor) and 39 (ALTER TABLE t). keysRows omits returning-06/07/24/25/19
    // (UPDATE, DELETE or WITH ... DELETE on the empty t has no key rows), 16 (no rewrite,
    // empty key set), composite 26/27/28/31/32, and 33/34/37/38/39. None is a
    // mode-dependent skip: each is not executable, not single-statement, or
    // state-dependent in reference mode.

    // sql-escapes.tsv holds 194 standard_conforming_strings=on rows: 174 exact texts and
    // 20 recorded 42601 states.
    @Test
    void nativeSqlRows(TestDatabase db) throws SQLException {
        try (Connection connection = connect(db)) {
            List<String> failures = new ArrayList<>();
            int rows = 0;
            for (String[] row : TestData.rows("sql-escapes.tsv")) {
                if (!row[1].equals("on")) {
                    continue;
                }
                rows++;
                String sql = TestData.unescape(row[2]);
                String expected = row[3];
                if (expected.startsWith("!")) {
                    try {
                        assertSqlState(expected.substring(1), () -> connection.nativeSQL(sql));
                    } catch (AssertionError failure) {
                        if (failures.size() < MAX_FAILURES) {
                            failures.add(row[0] + ": " + failure.getMessage());
                        }
                    }
                } else {
                    String actual = TestData.escape(connection.nativeSQL(sql));
                    if (!expected.equals(actual) && failures.size() < MAX_FAILURES) {
                        failures.add(row[0] + ": expected " + expected + " but was " + actual);
                    }
                }
            }
            assertEquals(194, rows, "standard_conforming_strings=on rows of sql-escapes.tsv");
            assertEquals("", String.join("\n", failures));
        }
    }

    @Test
    void splitRows(TestDatabase db) throws SQLException {
        try (Connection connection = connect(db)) {
            assertEquals(23, SPLIT_CASES.length, "split ids");
            checkRows(connection, "split-", 42, SPLIT_CASES);
        }
    }

    @Test
    void returningRows(TestDatabase db) throws SQLException {
        try (Connection connection = connect(db)) {
            assertEquals(35, RETURNING_CASES.length, "returning ids");
            checkRows(connection, "returning-", 40, RETURNING_CASES);
        }
    }

    @Test
    void keysRows(TestDatabase db) throws SQLException {
        try (Connection connection = connect(db)) {
            Map<String, List<String[]>> byId = cases("returning-", "gkall");
            assertEquals(40, byId.size(), "returning gkall/on ids");
            List<String> failures = new ArrayList<>();
            for (String id : KEY_IDS) {
                List<String[]> statements = byId.get(id);
                assertNotNull(statements, id);
                boolean expected = statements.get(0)[9].equals("true");
                createSchema(connection);
                try (PreparedStatement statement = connection.prepareStatement(
                        TestData.unescape(statements.get(0)[1]), RETURN_GENERATED_KEYS)) {
                    int parameters = parameterCount(statements);
                    for (int i = 1; i <= parameters; i++) {
                        statement.setObject(i, 1);
                    }
                    boolean first = statement.execute();
                    boolean actual;
                    try (ResultSet keys = statement.getGeneratedKeys()) {
                        actual = keys.next();
                    }
                    walk(first, statement); // drain without assertions; keys were read first
                    if (actual != expected && failures.size() < MAX_FAILURES) {
                        failures.add("sql-statements.tsv: " + id + ": expected keys=" + expected
                                + " but was " + actual);
                    }
                }
            }
            assertEquals(24, KEY_IDS.length, "keys ids");
            assertEquals("", String.join("\n", failures));
        }
    }

    /** Opens the class connection and asserts the session setting the recorded rows assume. */
    private static Connection connect(TestDatabase db) throws SQLException {
        Connection connection = db.connect();
        try {
            assertEquals("on", queryString(connection, "SHOW standard_conforming_strings"));
            return connection;
        } catch (SQLException | AssertionError failure) {
            connection.close();
            throw failure;
        }
    }

    /** Drops and recreates the only relation the groups need, as in the recording. */
    private static void createSchema(Connection connection) throws SQLException {
        update(connection, "DROP TABLE IF EXISTS t CASCADE",
                "CREATE TABLE t (id serial PRIMARY KEY, a int, b text)");
    }

    /** The rows of one group and variant of sql-statements.tsv with scs on, by id. */
    private static Map<String, List<String[]>> cases(String group, String variant) {
        Map<String, List<String[]>> byId = new LinkedHashMap<>();
        for (String[] row : TestData.rows("sql-statements.tsv")) {
            if (row[0].startsWith(group) && row[2].equals(variant) && row[3].equals("on")) {
                byId.computeIfAbsent(row[0], id -> new ArrayList<>()).add(row);
            }
        }
        return byId;
    }

    /** The total number of placeholders of one id: the sum of the parameters column. */
    private static int parameterCount(List<String[]> statements) {
        int parameters = 0;
        for (String[] row : statements) {
            if (!row[7].equals("-")) {
                parameters += Integer.parseInt(row[7]);
            }
        }
        return parameters;
    }

    /** Executes one prepared statement and returns one token per result: RS or UCn. */
    private static List<String> results(PreparedStatement statement) throws SQLException {
        return walk(statement.execute(), statement);
    }

    /** Walks the results that start with first; getMoreResults closes each result set. */
    private static List<String> walk(boolean first, PreparedStatement statement)
            throws SQLException {
        List<String> results = new ArrayList<>();
        boolean resultSet = first;
        while (resultSet || statement.getUpdateCount() != -1) {
            results.add(resultSet ? "RS" : "UC" + statement.getUpdateCount());
            resultSet = statement.getMoreResults();
        }
        return results;
    }

    /** Compares only whether each result is a result set; counts are state-dependent. */
    private static boolean sameShape(String[] expected, List<String> actual) {
        if (expected.length != actual.size()) {
            return false;
        }
        for (int i = 0; i < expected.length; i++) {
            if (expected[i].equals("RS") != actual.get(i).equals("RS")) {
                return false;
            }
        }
        return true;
    }

    private static void checkRows(Connection connection, String group, int recordedIds,
            String[][] expectedCases) throws SQLException {
        Map<String, List<String[]>> byId = cases(group, "ps");
        assertEquals(recordedIds, byId.size(), group + " ps/on ids");
        List<String> failures = new ArrayList<>();
        for (String[] expected : expectedCases) {
            String id = expected[0];
            String[] want = expected[1].split(",");
            List<String[]> statements = byId.get(id);
            assertNotNull(statements, id);
            assertEquals(Integer.parseInt(statements.get(0)[4]), want.length,
                    id + ": recorded count and literal length");
            createSchema(connection);
            try (PreparedStatement statement =
                    connection.prepareStatement(TestData.unescape(statements.get(0)[1]))) {
                int parameters = parameterCount(statements);
                for (int i = 1; i <= parameters; i++) {
                    statement.setObject(i, 1);
                }
                List<String> actual = results(statement);
                if (!sameShape(want, actual) && failures.size() < MAX_FAILURES) {
                    failures.add("sql-statements.tsv: " + id + ": expected "
                            + String.join(",", want) + " but was "
                            + String.join(",", actual));
                }
            }
        }
        assertEquals("", String.join("\n", failures));
    }
}