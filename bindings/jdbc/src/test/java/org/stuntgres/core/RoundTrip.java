package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.reflect.Method;
import java.sql.Array;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLXML;
import java.sql.Statement;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.TimeZone;
import org.stuntgres.testing.Mode;
import org.stuntgres.util.PGobject;
import org.stuntgres.util.PSQLException;

/** Runs the recorded conversion tables on live JDBC result rows. */
final class RoundTrip {
    private static final int MAX_MISMATCHES = 50;
    private static final String ARRAY_TEXT = ":toString=";

    @FunctionalInterface
    interface RowGetter {
        Object get(ResultSet resultSet) throws Exception;
    }

    private record Column(int index, String name, RowGetter getter) {}

    private record RowKey(String id, String jvm, String session) {
        static RowKey of(String[] row) {
            return new RowKey(row[0], row[1], row[2]);
        }
    }

    @FunctionalInterface
    private interface ArrayGetter {
        Object get() throws SQLException;
    }

    private record Access(Object value, Class<?> failure, String state, String message) {
        static Access observe(ArrayGetter getter) {
            try {
                return new Access(getter.get(), null, null, null);
            } catch (SQLException | RuntimeException e) {
                String state = e instanceof SQLException sql ? sql.getSQLState() : null;
                return new Access(null, e.getClass(), state, e.getMessage());
            }
        }

        boolean noData() {
            return "02000".equals(state)
                    && (failure == PSQLException.class || failure == PgJdbc.SQL_EXCEPTION);
        }

        String describe(boolean elements, boolean full) throws Exception {
            if (failure == null) {
                return elements ? valueText(value) : TestData.escape(String.valueOf(value));
            }
            String stateText = state == null ? "-" : state;
            if (full || (elements && failure == ArrayIndexOutOfBoundsException.class)) {
                return "!" + failure.getName() + "|" + stateText + "|" + TestData.escape(message);
            }
            return "!" + failure.getSimpleName() + "|" + stateText;
        }
    }

    private record ArrayOutcome(Access name, Access code, Access elements, String text) {
        static ArrayOutcome observe(Array array) {
            Access name = Access.observe(array::getBaseTypeName);
            Access code = Access.observe(array::getBaseType);
            Access elements = Access.observe(array::getArray);
            return new ArrayOutcome(name, code, elements, TestData.escape(array.toString()));
        }

        String describe(boolean full) throws Exception {
            if (!full && name.noData() && code.noData() && elements.noData()
                    && name.failure() == code.failure() && name.failure() == elements.failure()) {
                return "Array:!PSQLException|02000" + ARRAY_TEXT + text;
            }
            return "Array:" + name.describe(false, full) + ":" + code.describe(false, full)
                    + ":" + elements.describe(true, full) + ARRAY_TEXT + text;
        }
    }

    private record ExpectedFailure(Class<?> type, String state, String escapedMessage) {
        static ExpectedFailure parse(String field, Class<?> type, String className,
                boolean exactMessage) {
            String[] parts = field.split("\\|", 3);
            assertEquals(exactMessage ? 3 : 2, parts.length, field);
            assertEquals("!" + className, parts[0], field);
            String state = parts[1].equals("-") ? null : parts[1];
            return new ExpectedFailure(type, state, exactMessage ? parts[2] : null);
        }

        boolean matches(Access actual) {
            return type == actual.failure() && Objects.equals(state, actual.state())
                    && (escapedMessage == null || escapedMessage.equals(TestData.escape(
                            actual.message())));
        }
    }

    private record ReferenceArray(String cell, ExpectedFailure name, ExpectedFailure code,
            ExpectedFailure elements, String textAndNull) {
        static ReferenceArray parse(String cell, String policy) {
            boolean exactMessage = switch (policy) {
                case "exact" -> true;
                case "ignore" -> false;
                default -> throw new AssertionError("Unknown element message policy: " + policy);
            };
            // Only parse the trusted TSV. Actual accessor results stay separate.
            String[] fields = cell.split(":", 5);
            assertEquals(5, fields.length, cell);
            assertEquals("Array", fields[0], cell);
            assertTrue(fields[4].startsWith("toString="), cell);
            return new ReferenceArray(cell,
                    ExpectedFailure.parse(fields[1], PgJdbc.SQL_EXCEPTION, "PSQLException", true),
                    ExpectedFailure.parse(fields[2], PgJdbc.SQL_EXCEPTION, "PSQLException", true),
                    ExpectedFailure.parse(fields[3], ArrayIndexOutOfBoundsException.class,
                            ArrayIndexOutOfBoundsException.class.getName(), exactMessage),
                    fields[4].substring("toString=".length()));
        }

        boolean matches(ArrayOutcome actual, String nullSuffix) {
            return name.matches(actual.name()) && code.matches(actual.code())
                    && elements.matches(actual.elements())
                    && textAndNull.equals(actual.text() + nullSuffix);
        }
    }

    private static final class PgJdbc {
        static final Class<?> SQL_EXCEPTION = load("org.postgresql.util.PSQLException");
        static final Class<?> PG_OBJECT = load("org.postgresql.util.PGobject");
        static final Method GET_TYPE = accessor("getType");
        static final Method GET_VALUE = accessor("getValue");

        static Class<?> load(String name) {
            try {
                return Class.forName(name, false, RoundTrip.class.getClassLoader());
            } catch (ClassNotFoundException e) {
                throw new IllegalStateException("Missing pgjdbc test class " + name, e);
            }
        }

        private static Method accessor(String name) {
            try {
                return PG_OBJECT.getMethod(name);
            } catch (NoSuchMethodException e) {
                throw new IllegalStateException("Missing pgjdbc PGobject accessor " + name, e);
            }
        }
    }

    private static String objectClassName(Class<?> type) {
        String name = type.getName();
        return switch (name) {
            case "org.postgresql.util.PGobject", "org.postgresql.util.PGInterval",
                    "org.postgresql.util.PGmoney", "org.postgresql.geometric.PGbox",
                    "org.postgresql.geometric.PGcircle", "org.postgresql.geometric.PGline",
                    "org.postgresql.geometric.PGlseg", "org.postgresql.geometric.PGpath",
                    "org.postgresql.geometric.PGpoint", "org.postgresql.geometric.PGpolygon" ->
                type == PgJdbc.load(name)
                        ? "org.stuntgres" + name.substring("org.postgresql".length()) : name;
            default -> name;
        };
    }

    private static String valueText(Object value) throws Exception {
        if (value instanceof Array array) {
            return ArrayOutcome.observe(array).describe(false);
        }
        if (value != null && !(value instanceof PGobject) && PgJdbc.PG_OBJECT.isInstance(value)) {
            String type = (String) PgJdbc.GET_TYPE.invoke(value);
            String payload = (String) PgJdbc.GET_VALUE.invoke(value);
            return objectClassName(value.getClass()) + ":" + type + ":" + TestData.escape(payload);
        }
        if (value != null && value.getClass().isArray() && !(value instanceof byte[])) {
            StringBuilder text = new StringBuilder(value.getClass().getComponentType()
                    .getSimpleName()).append('[');
            int length = java.lang.reflect.Array.getLength(value);
            for (int i = 0; i < length; i++) {
                if (i != 0) {
                    text.append(',');
                }
                text.append(valueText(java.lang.reflect.Array.get(value, i)));
            }
            return text.append(']').toString();
        }
        if (value instanceof SQLXML xml) {
            return "SQLXML:" + TestData.escape(xml.getString());
        }
        return Repr.of(value);
    }

    private RoundTrip() {
    }

    /** Installs the recording's user types without replacing objects already installed. */
    static void createUserTypes(Connection connection) throws SQLException {
        try (Statement statement = connection.createStatement()) {
            statement.executeUpdate("CREATE SCHEMA IF NOT EXISTS s2");
            statement.executeUpdate("CREATE EXTENSION IF NOT EXISTS hstore");
            createType(statement, "public.mood", "CREATE TYPE public.mood AS ENUM"
                    + " ('sad', 'ok', 'happy')");
            createType(statement, "public.posint",
                    "CREATE DOMAIN public.posint AS int4 CHECK (VALUE > 0)");
            createType(statement, "public.shortname",
                    "CREATE DOMAIN public.shortname AS varchar(10) NOT NULL");
            createType(statement, "public.pair", "CREATE TYPE public.pair AS (a int4, b text)");
            createType(statement, "public.\"Mixed Case\"",
                    "CREATE TYPE public.\"Mixed Case\" AS ENUM ('x')");
            createType(statement, "s2.color", "CREATE TYPE s2.color AS ENUM ('red')");
            createType(statement, "s2.\"Odd.Name\"",
                    "CREATE TYPE s2.\"Odd.Name\" AS (x int4)");
        }
    }

    private static void createType(Statement statement, String name, String ddl)
            throws SQLException {
        boolean exists;
        try (ResultSet rows = statement.executeQuery(
                "SELECT pg_catalog.to_regtype('" + name + "') IS NOT NULL")) {
            assertTrue(rows.next());
            exists = rows.getBoolean(1);
        }
        if (!exists) {
            statement.executeUpdate(ddl);
        }
    }

    /** Checks the columns requested by name for all rows applicable to the JVM zone. */
    static void check(Connection connection, String resource, Map<String, RowGetter> getters)
            throws Exception {
        List<Column> columns = columns(resource, getters);
        boolean reference = Mode.current() == Mode.REFERENCE;
        Map<RowKey, ReferenceArray> supplements = reference && resource.equals("get-other.tsv")
                && getters.containsKey("getArray") ? referenceArrays() : Map.of();
        Map<String, String> queries = new HashMap<>();
        for (String[] value : TestData.rows("values.tsv")) {
            // Unlike the connection-free matrix, the live run needs the SQL, not its text output.
            queries.put(value[0], "SELECT " + TestData.unescape(value[5]));
        }
        Map<String, Matrix.Value> values = Matrix.values();
        String jvm = TimeZone.getDefault().getID();
        List<String> mismatches = new ArrayList<>();
        boolean exercised = false;
        try (Statement statement = connection.createStatement()) {
            for (String[] row : TestData.rows(resource)) {
                if (!matchesZone(row[1], jvm)) {
                    continue;
                }
                String query = queries.get(row[0]);
                assertTrue(query != null, () -> "No recorded SQL for " + row[0]);
                Matrix.Value value = values.get(row[0]);
                ReferenceArray supplement = supplements.isEmpty() ? null
                        : supplements.get(RowKey.of(row));
                for (int z = 0; z < Matrix.SESSION_ZONES.length; z++) {
                    String zone = Matrix.SESSION_ZONES[z];
                    if (matchesZone(row[2], zone)) {
                        compare(statement, resource, row, query, zone, value.texts[z] == null,
                                columns, reference, supplement, mismatches);
                        exercised = true;
                    }
                }
            }
        }
        assertTrue(exercised, () -> "No applicable cells in " + resource + " for " + jvm);
        if (!mismatches.isEmpty()) {
            throw new AssertionError(String.join("\n", mismatches));
        }
    }

    private static Map<RowKey, ReferenceArray> referenceArrays() {
        String resource = "get-other-reference.tsv";
        assertEquals(List.of("id", "jvm", "session", "getArray", "elementMessage"),
                List.of(TestData.header(resource)));
        Map<RowKey, ReferenceArray> result = new HashMap<>();
        for (String[] row : TestData.rows(resource)) {
            result.put(RowKey.of(row), ReferenceArray.parse(row[3], row[4]));
        }
        return result;
    }

    private static List<Column> columns(String resource, Map<String, RowGetter> getters) {
        String[] header = TestData.header(resource);
        List<Column> columns = new ArrayList<>(getters.size());
        for (int i = 3; i < header.length; i++) {
            for (String name : header[i].split("\\|")) {
                RowGetter getter = getters.get(name);
                if (getter != null) {
                    columns.add(new Column(i, name, getter));
                }
            }
        }
        assertTrue(!getters.isEmpty(), () -> "No getters requested for " + resource);
        assertEquals(getters.size(), columns.size(), () -> "Unmatched getters in " + resource);
        return columns;
    }

    private static boolean matchesZone(String recorded, String actual) {
        return recorded.equals("*") || recorded.equals(actual);
    }

    private static void compare(Statement statement, String resource, String[] row, String query,
            String zone, boolean sqlNull, List<Column> columns, boolean reference,
            ReferenceArray supplement, List<String> mismatches) throws Exception {
        statement.executeUpdate("SET TimeZone TO '" + zone + "'");
        try (ResultSet result = statement.executeQuery(query)) {
            assertTrue(result.next(), () -> "No row for " + row[0] + " (" + zone + "): " + query);
            for (Column column : columns) {
                ReferenceArray replacement = column.name().equals("getArray") ? supplement : null;
                String expected = replacement == null ? expectedCell(reference, row[column.index()])
                        : replacement.cell();
                String mismatch = cellMismatch(result, column.getter(), sqlNull, expected,
                        replacement);
                if (mismatch != null && mismatches.size() < MAX_MISMATCHES) {
                    mismatches.add(resource + ": " + row[0] + " (" + zone + ") " + column.name()
                            + ": " + mismatch);
                }
            }
        }
    }

    private static String expectedCell(boolean reference, String cell) {
        return reference ? cell : Matrix.expected(cell);
    }

    /** Checks a released cell on an already positioned row, also used by focused smoke tests. */
    static String cellMismatch(ResultSet result, RowGetter getter, boolean sqlNull, String cell)
            throws Exception {
        return cellMismatch(result, getter, sqlNull,
                expectedCell(Mode.current() == Mode.REFERENCE, cell), null);
    }

    private static String cellMismatch(ResultSet result, RowGetter getter, boolean sqlNull,
            String expected, ReferenceArray supplement) throws Exception {
        Object value;
        try {
            value = getter.get(result);
        } catch (Exception e) {
            String actual = Repr.error(e);
            return supplement == null && expected.equals(actual) ? null
                    : mismatch(expected, actual);
        }
        boolean wasNull = result.wasNull();
        String suffix = sqlNull || wasNull ? " wasNull=" + wasNull : "";
        if (value instanceof Array array) {
            ArrayOutcome outcome = ArrayOutcome.observe(array);
            if (supplement != null) {
                return supplement.matches(outcome, suffix) ? null
                        : mismatch(expected, outcome.describe(true) + suffix);
            }
            String actual = outcome.describe(false) + suffix;
            return expected.equals(actual) ? null : mismatch(expected, actual);
        }
        String actual = valueText(value) + suffix;
        return supplement == null && expected.equals(actual) ? null : mismatch(expected, actual);
    }

    private static String mismatch(String expected, String actual) {
        return "expected " + expected + " but was " + actual;
    }
}
