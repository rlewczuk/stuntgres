package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.Array;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.time.OffsetDateTime;
import java.util.List;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class RoundTripSmokeTest {
    @Test
    void getStringColumn(TestDatabase db) throws Exception {
        try (Connection connection = db.connect()) {
            RoundTrip.createUserTypes(connection);
            RoundTrip.check(connection, "get-string.tsv", Map.of("getString", rs -> rs.getString(1)));
        }
    }

    @Test
    void userTypesExist(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            RoundTrip.createUserTypes(connection);
            assertEnums(connection);
        }
        try (Connection connection = db.connect()) {
            RoundTrip.createUserTypes(connection);
            assertEnums(connection);
        }
    }

    @Test
    void mismatchIsReported(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            RoundTrip.createUserTypes(connection);
            AssertionError mismatch = assertThrows(AssertionError.class,
                    () -> RoundTrip.check(connection, "get-string.tsv",
                            Map.of("getString", rs -> "wrong")));
            List<String> lines = mismatch.getMessage().lines().toList();
            assertEquals(50, lines.size(), mismatch::getMessage);
            assertEquals("get-string.tsv: bool-001 (UTC) getString: expected String:t"
                    + " but was String:wrong", lines.get(0));
        }
    }

    @Test
    void arrayOutcomes(TestDatabase db) throws Exception {
        try (Connection connection = db.connect();
                Statement sql = connection.createStatement()) {
            sql.executeUpdate("SET TimeZone TO 'UTC'");
            checkArray(sql, "'{}'::int4[]", "Array:int4:4:Integer[]:toString={}");
            checkArray(sql, "'{1,NULL,3}'::int4[]",
                    "Array:int4:4:Integer[Integer:1,null,Integer:3]:toString={1,NULL,3}");
            checkArray(sql, "'{{1,2},{3,4}}'::int4[]",
                    "Array:int4:4:Integer[][Integer[Integer:1,Integer:2],"
                    + "Integer[Integer:3,Integer:4]]:toString={{1,2},{3,4}}");
            checkCell(sql, "'t'::bool", "getArray", false, "Array:!PSQLException|02000:toString=t",
                    rs -> rs.getArray(1));
            checkCell(sql, "'{1.50,NaN,NULL}'::numeric[]", "getArray", false,
                    "Array:numeric:2:!PSQLException|22003:toString={1.50,NaN,NULL}",
                    rs -> rs.getArray(1));
            checkCell(sql, "NULL::int4[]", "getArray", true, "null wasNull=true",
                    rs -> rs.getArray(1));
        }
    }

    @Test
    void objectOutcomes(TestDatabase db) throws Exception {
        try (Connection connection = db.connect();
                Statement sql = connection.createStatement()) {
            sql.executeUpdate("SET TimeZone TO 'UTC'");
            checkCell(sql, "'{\"a\":1}'::json", "getObject", false,
                    "org.stuntgres.util.PGobject:json:{\"a\":1}", rs -> rs.getObject(1));
            checkCell(sql, "'(1,2)'::point", "getObject", false,
                    "org.stuntgres.geometric.PGpoint:point:(1.0,2.0)", rs -> rs.getObject(1));
            if (Mode.current() == Mode.REFERENCE) {
                // JDBC-XML-03-JDBC owns the Stuntgres getter, not the SQLXML formatter.
                checkCell(sql, "'<a b=\"c\">t</a>'::xml", "getObject", false,
                        "SQLXML:<a b=\"c\">t</a>", rs -> rs.getObject(1));
            }
        }
    }

    @Test
    void getterErrors(TestDatabase db) throws Exception {
        try (Connection connection = db.connect();
                Statement sql = connection.createStatement()) {
            sql.executeUpdate("SET TimeZone TO 'UTC'");
            checkCell(sql, "'t'::bool", "getObject(UUID)", false, "!ClassCastException|-",
                    rs -> rs.getObject(1, UUID.class));
            checkCell(sql, "'t'::bool", "getDate", false, "!ArrayIndexOutOfBoundsException|-",
                    rs -> rs.getDate(1));
            checkCell(sql, "'24:00:00+00'::timetz", "getObject(OffsetDateTime)", false,
                    "!DateTimeException|-", rs -> rs.getObject(1, OffsetDateTime.class));
            if (Mode.current() == Mode.REFERENCE) {
                assertEquals("expected !PSQLException|22023 but was !ClassCastException|-",
                        compareCell(sql, "'t'::bool", false, "!PSQLException|22023",
                                rs -> rs.getObject(1, UUID.class)));
            }
        }
    }

    private static void checkArray(Statement sql, String expression, String cell) throws Exception {
        checkCell(sql, expression, "getArray", false, cell, rs -> rs.getArray(1));
        checkCell(sql, expression, "getObject(Array)", false, cell,
                rs -> rs.getObject(1, Array.class));
    }

    private static void checkCell(Statement sql, String expression, String method, boolean sqlNull,
            String cell, RoundTrip.RowGetter getter) throws Exception {
        String mismatch = compareCell(sql, expression, sqlNull, cell, getter);
        assertNull(mismatch, () -> "SELECT " + expression + " " + method + ": " + mismatch);
    }

    private static String compareCell(Statement sql, String expression, boolean sqlNull,
            String cell, RoundTrip.RowGetter getter) throws Exception {
        try (ResultSet rows = sql.executeQuery("SELECT " + expression)) {
            assertTrue(rows.next());
            return RoundTrip.cellMismatch(rows, getter, sqlNull, cell);
        }
    }

    private static void assertEnums(Connection connection) throws SQLException {
        try (Statement statement = connection.createStatement();
                ResultSet rows = statement.executeQuery("SELECT 'ok'::mood, 'red'::s2.color")) {
            assertTrue(rows.next());
            assertEquals("ok", rows.getString(1));
            assertEquals("red", rows.getString(2));
            assertFalse(rows.next());
        }
    }
}
