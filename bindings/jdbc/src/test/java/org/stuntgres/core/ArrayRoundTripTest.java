package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.math.BigDecimal;
import java.nio.BufferUnderflowException;
import java.sql.Array;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Time;
import java.sql.Timestamp;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TimeZone;
import java.util.UUID;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.geometric.PGbox;
import org.stuntgres.geometric.PGpoint;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PGobject;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class ArrayRoundTripTest {
    private static final TimeZone UTC = TimeZone.getTimeZone("UTC");
    private static TimeZone previousZone;

    private static final String JAGGED = "int4 Integer[][]{{1,2},{3}}";
    private static final String EMPTY_2D = "int4 Integer[][]{}";
    private static final String NULL_SUB_ARRAY = "int4 Integer[][]{{1},null}";
    private static final Set<String> CLASS_STATE_LABELS = Set.of(
            "nosuchtype Integer[]{1}", "null Integer[]{1}",
            "bytea Object[]{byte[]}", "int4 String(not array)");

    private static Map<String, CreateCase> cases;
    private static final List<ParameterCase> PARAMETERS = parameters();
    private static final Map<String, AccessCall> ACCESS_CALLS = accessCalls();
    private static final List<String> EXPRESSIONS = List.of(
            "'{1,2,3}'::int4[]",
            "'{}'::int4[]",
            "'{{1,2},{3,4}}'::int4[]",
            "'{1,NULL,3}'::int4[]",
            "'[0:2]={1,2,3}'::int4[]",
            "'{a,NULL,\"b c\"}'::text[]",
            "'{{a,b},{c,d}}'::text[]",
            "'{1.50,NaN}'::numeric[]",
            "'{t,f}'::bool[]",
            "'{\"(1,2)\"}'::point[]",
            "'{ok,sad}'::mood[]",
            "'{\"2020-01-02 10:11:12\"}'::timestamp[]",
            "'{{{1,2},{3,4}},{{5,6},{7,8}}}'::int4[]");
    private static final List<String> CALL_IDS = List.of(
            "getArray()", "getArray(1,2)", "getArray(2,1)", "getArray(2,5)", "getArray(0,1)",
            "getArray(1,0)", "getArray(4,1)", "getArray(emptyMap)", "getArray(map)",
            "getBaseTypeName", "getBaseType", "toString", "getResultSet()",
            "getResultSet(2,2)", "getResultSet(0,1)", "getResultSet(emptyMap)",
            "free;getArray", "free;toString", "free;free", "free;getBaseTypeName");

    private record CreateCase(String label, String typeName, Object elements,
            boolean extension) {}

    private record ParameterCase(String elementName, int sqlType, int arrayOid, Object array,
            String[] elements) {}

    private record AccessCall(String id, Call call) {}

    @FunctionalInterface
    private interface Call {
        Object call(Array array) throws Exception;
    }

    @FunctionalInterface
    private interface Observation {
        String get() throws Exception;
    }

    @BeforeAll
    static void prepare(TestDatabase db) throws SQLException {
        previousZone = TimeZone.getDefault();
        TimeZone.setDefault(UTC);
        // java.sql.Date/Time/Timestamp.valueOf read the JVM default zone, so the case
        // inputs must be built only after the UTC switch (F1), never in a static field.
        cases = createCases();
        try (Connection connection = db.connect()) {
            RoundTrip.createUserTypes(connection);
        }
    }

    @AfterAll
    static void restoreZone() {
        TimeZone.setDefault(previousZone);
    }

    @Test
    void arrayParameters(TestDatabase db) throws Exception {
        assertEquals(10, PARAMETERS.size(), "array parameter cases");
        List<Executable> checks = new ArrayList<>();
        try (Connection connection = db.connect()) {
            for (ParameterCase parameter : PARAMETERS) {
                checks.add(() -> assertParameter(parameter, connection));
            }
            assertAll("array parameters", checks);
        }
    }

    @Test
    void createArrayOfRows(TestDatabase db) throws Exception {
        List<String[]> rows = TestData.rows("array-format.tsv");
        assertEquals(51, rows.size(), "array-format.tsv rows");
        boolean reference = db.mode() == Mode.REFERENCE;
        List<Executable> checks = new ArrayList<>();
        try (Connection connection = db.connect()) {
            for (String[] row : rows) {
                CreateCase testCase = cases.get(row[0]);
                assertNotNull(testCase, () -> "no case for " + row[0]);
                checks.add(() -> assertCreateRow(testCase, row[1], reference, connection));
            }
            assertEquals(51, checks.size(), "array-format.tsv checks");
            assertAll("array-format.tsv", checks);
        }
    }

    @Test
    void arrayAccessRows(TestDatabase db) throws Exception {
        List<String[]> rows = TestData.rows("array-access.tsv");
        assertEquals(260, rows.size(), "array-access.tsv rows");
        boolean reference = db.mode() == Mode.REFERENCE;
        List<Executable> checks = new ArrayList<>();
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            for (String[] row : rows) {
                AccessCall call = ACCESS_CALLS.get(row[1]);
                assertNotNull(call, () -> "no call for " + row[1]);
                checks.add(() -> assertAccessRow(statement, row, call, reference));
            }
            assertEquals(260, checks.size(), "array-access.tsv checks");
            assertAll("array-access.tsv", checks);
        }
    }

    @Test
    void tableCoverage() {
        List<String[]> format = TestData.rows("array-format.tsv");
        assertEquals(51, format.size(), "array-format.tsv rows");
        List<String> labels = new ArrayList<>();
        for (String[] row : format) {
            labels.add(row[0]);
        }
        assertEquals(labels, new ArrayList<>(cases.keySet()), "array-format.tsv cases");
        for (String label : List.of(JAGGED, EMPTY_2D, NULL_SUB_ARRAY)) {
            assertTrue(cases.containsKey(label), label);
        }
        for (String label : CLASS_STATE_LABELS) {
            assertTrue(cases.containsKey(label), label);
        }

        List<String[]> access = TestData.rows("array-access.tsv");
        assertEquals(260, access.size(), "array-access.tsv rows");
        List<String> expressions = new ArrayList<>();
        List<String> ids = new ArrayList<>();
        Map<String, Integer> expressionCounts = new HashMap<>();
        Map<String, Integer> callCounts = new HashMap<>();
        for (String[] row : access) {
            if (!expressions.contains(row[0])) {
                expressions.add(row[0]);
            }
            if (!ids.contains(row[1])) {
                ids.add(row[1]);
            }
            expressionCounts.merge(row[0], 1, Integer::sum);
            callCounts.merge(row[1], 1, Integer::sum);
        }
        assertEquals(EXPRESSIONS, expressions, "array-access.tsv expressions");
        assertEquals(CALL_IDS, ids, "array-access.tsv calls");
        assertEquals(CALL_IDS, new ArrayList<>(ACCESS_CALLS.keySet()), "access call table");
        for (String expression : EXPRESSIONS) {
            assertEquals(20, expressionCounts.get(expression), expression);
        }
        for (String id : CALL_IDS) {
            assertEquals(13, callCounts.get(id), id);
        }

        List<String[]> types = TestData.rows("types.tsv");
        for (ParameterCase parameter : PARAMETERS) {
            String[] row = null;
            for (String[] candidate : types) {
                if (candidate[0].equals(parameter.elementName())) {
                    row = candidate;
                    break;
                }
            }
            assertNotNull(row, parameter.elementName());
            assertEquals(parameter.arrayOid(), Integer.parseInt(row[2]), parameter.elementName());
            assertEquals(parameter.sqlType(), Integer.parseInt(row[3]), parameter.elementName());
        }
    }

    private static void assertParameter(ParameterCase parameter, Connection connection)
            throws Exception {
        try (PreparedStatement typed = connection.prepareStatement("SELECT pg_typeof(?)::oid")) {
            typed.setObject(1, parameter.array());
            try (ResultSet result = typed.executeQuery()) {
                assertTrue(result.next());
                assertEquals(parameter.arrayOid(), result.getInt(1),
                        parameter.elementName() + " array OID");
            }
        }
        try (PreparedStatement value = connection.prepareStatement("SELECT ?")) {
            value.setObject(1, parameter.array());
            try (ResultSet result = value.executeQuery()) {
                assertTrue(result.next());
                Array array = result.getArray(1);
                try {
                    assertEquals(parameter.elementName(), array.getBaseTypeName());
                    assertEquals(parameter.sqlType(), array.getBaseType());
                    Object read = array.getArray();
                    assertEquals(2, java.lang.reflect.Array.getLength(read));
                    for (int i = 0; i < 2; i++) {
                        assertEquals(parameter.elements()[i],
                                render(java.lang.reflect.Array.get(read, i)),
                                parameter.elementName() + " element " + i);
                    }
                } finally {
                    array.free();
                }
            }
        }
    }

    private static void assertCreateRow(CreateCase testCase, String recorded, boolean reference,
            Connection connection) throws Exception {
        if (CLASS_STATE_LABELS.contains(testCase.label())) {
            assertRecordedError(recorded, () -> create(testCase, connection));
            return;
        }
        if (reference && testCase.label().equals(NULL_SUB_ARRAY)) {
            assertThrows(NullPointerException.class, () -> create(testCase, connection));
            return;
        }
        Array array = create(testCase, connection);
        try {
            if (testCase.label().equals(JAGGED)) {
                if (reference) {
                    assertThrows(BufferUnderflowException.class, () -> array.toString());
                } else {
                    assertEquals("int4", array.getBaseTypeName());
                    assertEquals(4, array.getBaseType());
                    assertEquals("Integer[][Integer[Integer:1,Integer:2],Integer[Integer:3]]",
                            renderElements(array.getArray()));
                    assertEquals("Integer[][Integer[Integer:1,Integer:2],Integer[Integer:3]]",
                            parseBack(array.toString(), "int4"));
                }
            } else if (testCase.label().equals(EMPTY_2D) && !reference) {
                assertEquals("int4", array.getBaseTypeName());
                assertEquals(4, array.getBaseType());
                assertEquals("Integer[]", renderElements(array.getArray()));
                assertEquals("Integer[]", parseBack(array.toString(), "int4"));
            } else if (testCase.label().equals(NULL_SUB_ARRAY)) {
                assertEquals("int4", array.getBaseTypeName());
                assertEquals(4, array.getBaseType());
                assertThrows(NullPointerException.class, () -> array.getArray());
                assertEquals("{{\"1\"},NULL}", array.toString());
                assertEquals("!NullPointerException|-", parseBack(array.toString(), "int4"));
            } else {
                assertRecordedCell(array, recorded, reference);
            }
        } finally {
            array.free();
        }
    }

    private static void assertAccessRow(Statement statement, String[] row, AccessCall call,
            boolean reference) throws Exception {
        try (ResultSet result = statement.executeQuery("SELECT " + row[0])) {
            assertTrue(result.next(), row[0]);
            Array array = result.getArray(1);
            try {
                assertEquals(expectedAccess(row[2], row[1], reference), observe(call, array),
                        row[0] + " " + row[1]);
            } finally {
                array.free();
            }
        }
    }

    private static void assertRecordedCell(Array array, String recorded, boolean reference)
            throws Exception {
        String[] fields = arrayCellFields(recorded);
        assertEquals(fields[0], array.getBaseTypeName());
        assertEquals(fields[1], String.valueOf(array.getBaseType()));
        if (fields[2].startsWith("!")) {
            Throwable thrown = assertThrows(Throwable.class, array::getArray);
            assertEquals(recordedError(fields[2]), Repr.error(thrown));
        } else {
            assertEquals(fields[2], renderElements(array.getArray()));
        }
        if (reference) {
            assertEquals(fields[3], TestData.escape(array.toString()));
            return;
        }
        if (TestData.unescape(fields[3]) == null) {
            assertNull(array.toString());
            return;
        }
        assertEquals(expectedElements(fields[2]), parseBack(array.toString(), fields[0]));
    }

    private static void assertRecordedError(String recorded, Executable call) {
        Throwable thrown = assertThrows(Throwable.class, call);
        assertEquals(recordedError(recorded), Repr.error(thrown));
    }

    /** Splits Array:name:code:elements:toString=text; names never contain a colon. */
    private static String[] arrayCellFields(String cell) {
        int nameEnd = cell.indexOf(':', "Array:".length());
        int codeEnd = cell.indexOf(':', nameEnd + 1);
        int textStart = cell.lastIndexOf(":toString=");
        return new String[] {
            cell.substring("Array:".length(), nameEnd),
            cell.substring(nameEnd + 1, codeEnd),
            cell.substring(codeEnd + 1, textStart),
            cell.substring(textStart + ":toString=".length())};
    }

    /** Reduces a recorded error cell to its simple class name and SQLState. */
    private static String recordedError(String cell) {
        String[] parts = cell.substring(1).split("\\|", 3);
        String name = parts[0].substring(parts[0].lastIndexOf('.') + 1);
        return "!" + name + "|" + parts[1];
    }

    private static String expectedElements(String field) {
        return field.startsWith("!") ? recordedError(field) : field;
    }

    /**
     * Returns the compared form of an array-access cell. Reference mode alone spells
     * {@code free;getBaseTypeName} as an AssertionError: pgjdbc's
     * {@code org.postgresql.util.internal.Nullness.castNonNull} is an {@code assert}
     * (Nullness.java:22) reached from {@code PgArray.getConnection} (PgArray.java:110),
     * and Surefire enables assertions ({@code -ea}) by default, so the recorder's
     * NullPointerException becomes an AssertionError. Oracle and server keep the recording.
     */
    private static String expectedAccess(String cell, String callId, boolean reference) {
        if (!cell.startsWith("!")) {
            return Matrix.expected(cell);
        }
        String expected = recordedError(cell);
        if (reference && callId.equals("free;getBaseTypeName")
                && expected.equals("!NullPointerException|-")) {
            return "!AssertionError|-";
        }
        return expected;
    }

    private static String observe(AccessCall accessCall, Array array) {
        try {
            return render(accessCall.call().call(array));
        } catch (Exception | AssertionError e) {
            // F2: the reference-mode free;getBaseTypeName failure is an Error, not an Exception.
            return Repr.error(e);
        }
    }

    private static Array create(CreateCase testCase, Connection connection) throws Exception {
        if (testCase.extension()) {
            return extensionArrayOf(connection, testCase.typeName(), testCase.elements());
        }
        return connection.createArrayOf(testCase.typeName(), (Object[]) testCase.elements());
    }

    private static Array extensionArrayOf(Connection connection, String typeName, Object elements)
            throws Exception {
        Class<?> contract = Class.forName(Mode.current() == Mode.REFERENCE
                ? "org.postgresql.PGConnection" : "org.stuntgres.PGConnection");
        Object extension = connection.unwrap(contract);
        Method method = contract.getMethod("createArrayOf", String.class, Object.class);
        try {
            return (Array) method.invoke(extension, typeName, elements);
        } catch (InvocationTargetException e) {
            Throwable cause = e.getCause();
            if (cause instanceof SQLException) {
                throw (SQLException) cause;
            }
            if (cause instanceof RuntimeException) {
                throw (RuntimeException) cause;
            }
            if (cause instanceof Error) {
                throw (Error) cause;
            }
            throw new IllegalStateException(cause);
        }
    }

    private static Repr.Raw describe(ResultSet rows) throws Exception {
        ResultSetMetaData meta = rows.getMetaData();
        StringBuilder text = new StringBuilder("cols=");
        for (int i = 1; i <= meta.getColumnCount(); i++) {
            if (i > 1) {
                text.append(',');
            }
            text.append(meta.getColumnLabel(i)).append(':').append(meta.getColumnTypeName(i))
                    .append(':').append(meta.getColumnType(i));
        }
        text.append(" type=").append(rows.getType()).append(" rows=");
        try (rows) {
            while (rows.next()) {
                text.append('(').append(render(rows.getObject(1))).append(';')
                        .append(render(rows.getObject(2))).append(";getString=")
                        .append(render(rows.getString(2))).append(')');
            }
        }
        return new Repr.Raw("String:" + TestData.escape(text.toString()));
    }

    private static String render(Object value) throws Exception {
        if (value instanceof Array) {
            return arrayCell((Array) value);
        }
        if (value == null) {
            return "null";
        }
        if (value instanceof PGobject) {
            PGobject object = (PGobject) value;
            return object.getClass().getName() + ":" + object.getType() + ":"
                    + TestData.escape(object.getValue());
        }
        if (PgJdbc.PG_OBJECT.isInstance(value)) {
            String type = (String) PgJdbc.GET_TYPE.invoke(value);
            String payload = (String) PgJdbc.GET_VALUE.invoke(value);
            return mirror(value.getClass()) + ":" + type + ":" + TestData.escape(payload);
        }
        if (value.getClass().isArray() && !(value instanceof byte[])) {
            return renderElements(value);
        }
        return Repr.of(value);
    }

    private static String renderElements(Object value) throws Exception {
        if (value == null) {
            return "null";
        }
        if (!value.getClass().isArray()) {
            return render(value);
        }
        StringBuilder text = new StringBuilder(value.getClass().getComponentType().getSimpleName());
        text.append('[');
        for (int i = 0; i < java.lang.reflect.Array.getLength(value); i++) {
            if (i > 0) {
                text.append(',');
            }
            text.append(render(java.lang.reflect.Array.get(value, i)));
        }
        return text.append(']').toString();
    }

    private static String arrayCell(Array array) {
        return "Array:" + observed(array::getBaseTypeName) + ":"
                + observed(() -> String.valueOf(array.getBaseType())) + ":"
                + observed(() -> renderElements(array.getArray())) + ":toString="
                + observed(() -> TestData.escape(array.toString()));
    }

    private static String observed(Observation observation) {
        try {
            return observation.get();
        } catch (Exception e) {
            return Repr.error(e);
        }
    }

    /** Mirrors the ten pgjdbc value classes the recorded tables spell as org.stuntgres. */
    private static String mirror(Class<?> type) {
        String name = type.getName();
        switch (name) {
            case "org.postgresql.util.PGobject":
            case "org.postgresql.util.PGInterval":
            case "org.postgresql.util.PGmoney":
            case "org.postgresql.geometric.PGbox":
            case "org.postgresql.geometric.PGcircle":
            case "org.postgresql.geometric.PGline":
            case "org.postgresql.geometric.PGlseg":
            case "org.postgresql.geometric.PGpath":
            case "org.postgresql.geometric.PGpoint":
            case "org.postgresql.geometric.PGpolygon":
                return type == PgJdbc.load(name)
                        ? "org.stuntgres" + name.substring("org.postgresql".length()) : name;
            default:
                return name;
        }
    }

    private static PgType elementType(String baseTypeName) throws SQLException {
        int arrayOid = TypeTable.arrayOidByElementName(baseTypeName.replace("\"", ""),
                Matrix.LOOKUP);
        PgType array = TypeTable.find(arrayOid, Matrix.LOOKUP);
        assertNotNull(array, () -> "no array type for " + baseTypeName);
        PgType element = TypeTable.find(array.elementOid(), Matrix.LOOKUP);
        assertNotNull(element, () -> "no element type for " + baseTypeName);
        return element;
    }

    private static ConversionContext context() {
        return new ConversionContext(TimeZone.getDefault(), Matrix.LOOKUP, false, false);
    }

    private static String parseBack(String text, String baseTypeName) throws Exception {
        try {
            return renderElements(ObjectGetters.getArray(text, elementType(baseTypeName),
                    context()));
        } catch (Exception e) {
            return Repr.error(e);
        }
    }

    private static final class PgJdbc {
        static final Class<?> PG_OBJECT = load("org.postgresql.util.PGobject");
        static final Method GET_TYPE = accessor("getType");
        static final Method GET_VALUE = accessor("getValue");

        static Class<?> load(String name) {
            try {
                return Class.forName(name, false, ArrayRoundTripTest.class.getClassLoader());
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

        private PgJdbc() {
        }
    }

    private static Map<String, CreateCase> createCases() {
        Map<String, CreateCase> cases = new LinkedHashMap<>();
        add(cases, "int4 Integer[]{1,2,3}", "int4", new Integer[] {1, 2, 3}, false);
        add(cases, "int4 Integer[]{}", "int4", new Integer[] {}, false);
        add(cases, "int4 Integer[]{1,null}", "int4", new Integer[] {1, null}, false);
        add(cases, "int4 Integer[][]{{1,2},{3,4}}", "int4",
                new Integer[][] {{1, 2}, {3, 4}}, false);
        add(cases, "int4 Integer[][]{{1,2},{3}}", "int4", new Integer[][] {{1, 2}, {3}}, false);
        add(cases, "int4 Integer[][]{{},{}}", "int4", new Integer[][] {{}, {}}, false);
        add(cases, "int4 Integer[][]{}", "int4", new Integer[][] {}, false);
        add(cases, "int4 Integer[][]{{1},null}", "int4", new Integer[][] {{1}, null}, false);
        add(cases, "int4 Integer[][][]{{{1}}}", "int4", new Integer[][][] {{{1}}}, false);
        add(cases, "int4 Object[]{\"1\",2L,3.0}", "int4", new Object[] {"1", 2L, 3.0}, false);
        add(cases, "int4 Object[]{Object[]{1},Object[]{2}}", "int4",
                new Object[] {new Object[] {1}, new Object[] {2}}, false);
        add(cases, "int4 String[]{\"1\",\"x\"}", "int4", new String[] {"1", "x"}, false);
        add(cases, "int4 null", "int4", (Object[]) null, false);
        add(cases, "int4 Object[]{int[]{1,2}}", "int4",
                new Object[] {new int[] {1, 2}}, false);
        add(cases, "INT4 Integer[]{1}", "INT4", new Integer[] {1}, false);
        add(cases, "integer Integer[]{1}", "integer", new Integer[] {1}, false);
        add(cases, "int Integer[]{1}", "int", new Integer[] {1}, false);
        add(cases, "nosuchtype Integer[]{1}", "nosuchtype", new Integer[] {1}, false);
        add(cases, "null Integer[]{1}", null, new Integer[] {1}, false);
        add(cases, "int2 Short[]{1,-1}", "int2", new Short[] {1, -1}, false);
        add(cases, "int8 Long[]{9223372036854775807}", "int8",
                new Long[] {Long.MAX_VALUE}, false);
        add(cases, "float4 Float[]{1.5,NaN,Inf}", "float4",
                new Float[] {1.5f, Float.NaN, Float.POSITIVE_INFINITY, 0.1f}, false);
        add(cases, "float8 Double[]{1.5,NaN,-Inf,1e300}", "float8",
                new Double[] {1.5, Double.NaN, Double.NEGATIVE_INFINITY, 1e300, 0.1}, false);
        add(cases, "numeric BigDecimal[]{1.50,null,1E+3}", "numeric",
                new BigDecimal[] {new BigDecimal("1.50"), null, new BigDecimal("1E+3")}, false);
        add(cases, "bool Boolean[]{true,false,null}", "bool",
                new Boolean[] {true, false, null}, false);
        add(cases, "text String[] special", "text", new String[] {"a b", "c,d", "e\"f", "g\\h",
            null, "NULL", "", "{x}", "null", "a'b", "tab\there", "nl\nx", " lead", "ü😀",
            "a;b", "}"}, false);
        add(cases, "text String[][]", "text",
                new String[][] {{"a", "b"}, {"c", null}}, false);
        add(cases, "varchar String[]{a}", "varchar", new String[] {"a"}, false);
        add(cases, "text Object[]{1,true,2.5}", "text", new Object[] {1, true, 2.5}, false);
        add(cases, "bytea byte[][]", "bytea",
                new byte[][] {{0, (byte) 0xff, 0x41}, {}, null}, false);
        add(cases, "bytea Object[]{byte[]}", "bytea", new Object[] {new byte[] {1, 2}}, false);
        add(cases, "date Date[]", "date", new java.sql.Date[] {
            java.sql.Date.valueOf("2020-01-02"), null}, false);
        add(cases, "timestamp Timestamp[]", "timestamp",
                new Timestamp[] {Timestamp.valueOf("2020-01-02 10:11:12.123456789")}, false);
        add(cases, "timestamptz Timestamp[]", "timestamptz",
                new Timestamp[] {Timestamp.valueOf("2020-01-02 10:11:12.5")}, false);
        add(cases, "time Time[]", "time", new Time[] {Time.valueOf("10:11:12")}, false);
        add(cases, "uuid UUID[]", "uuid", new UUID[] {
            UUID.fromString("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"), null}, false);
        add(cases, "json String[]", "json",
                new String[] {"{\"a\":1}", "[1,2]"}, false);
        add(cases, "point PGpoint[]", "point",
                new Object[] {new PGpoint(1, 2), new PGpoint(3, 4)}, false);
        add(cases, "box PGbox[]", "box",
                new Object[] {new PGbox(1, 2, 3, 4), new PGbox(5, 6, 7, 8)}, false);
        add(cases, "mood String[]", "mood", new String[] {"ok", "sad"}, false);
        add(cases, "s2.color String[]", "s2.color", new String[] {"red"}, false);
        add(cases, "int4 int[]{1,2}", "int4", new int[] {1, 2}, true);
        add(cases, "int8 long[]{1,2}", "int8", new long[] {1, 2}, true);
        add(cases, "float8 double[]{1.5,NaN}", "float8",
                new double[] {1.5, Double.NaN}, true);
        add(cases, "float4 float[]{1.5}", "float4", new float[] {1.5f}, true);
        add(cases, "int2 short[]{1}", "int2", new short[] {1}, true);
        add(cases, "bool boolean[]{true,false}", "bool",
                new boolean[] {true, false}, true);
        add(cases, "int4 int[][]{{1,2},{3,4}}", "int4",
                new int[][] {{1, 2}, {3, 4}}, true);
        add(cases, "text int[]{1,2}", "text", new int[] {1, 2}, true);
        add(cases, "int4 String(not array)", "int4", "x", true);
        add(cases, "int4 null (PGConnection)", "int4", null, true);
        return cases;
    }

    private static void add(Map<String, CreateCase> cases, String label, String typeName,
            Object elements, boolean extension) {
        CreateCase testCase = new CreateCase(label, typeName, elements, extension);
        if (cases.put(label, testCase) != null) {
            throw new IllegalStateException("duplicate case " + label);
        }
    }

    private static List<ParameterCase> parameters() {
        return List.of(
                new ParameterCase("int4", 4, 1007, new int[] {1, 2},
                        new String[] {"Integer:1", "Integer:2"}),
                new ParameterCase("int8", -5, 1016, new long[] {1, 2},
                        new String[] {"Long:1", "Long:2"}),
                new ParameterCase("int2", 5, 1005, new short[] {1, 2},
                        new String[] {"Short:1", "Short:2"}),
                new ParameterCase("float4", 7, 1021, new float[] {1.0f, 2.0f},
                        new String[] {"Float:0x1.0p0", "Float:0x1.0p1"}),
                new ParameterCase("float8", 8, 1022, new double[] {1.0, 2.0},
                        new String[] {"Double:0x1.0p0", "Double:0x1.0p1"}),
                new ParameterCase("bool", -7, 1000, new boolean[] {true, false},
                        new String[] {"Boolean:true", "Boolean:false"}),
                new ParameterCase("varchar", 12, 1015, new String[] {"a", "b"},
                        new String[] {"String:a", "String:b"}),
                new ParameterCase("bytea", -2, 1001,
                        new byte[][] {{0, (byte) 0xff}, {0x41}},
                        new String[] {"byte[]:00ff", "byte[]:41"}),
                new ParameterCase("numeric", 2, 1231,
                        new BigDecimal[] {new BigDecimal("1.5"), null},
                        new String[] {"BigDecimal:1.5", "null"}),
                new ParameterCase("uuid", 1111, 2951, new UUID[] {
                    UUID.fromString("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"), null},
                        new String[] {
                            "UUID:a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", "null"}));
    }

    private static Map<String, AccessCall> accessCalls() {
        Map<String, AccessCall> calls = new LinkedHashMap<>();
        add(calls, "getArray()", array -> array.getArray());
        add(calls, "getArray(1,2)", array -> array.getArray(1, 2));
        add(calls, "getArray(2,1)", array -> array.getArray(2, 1));
        add(calls, "getArray(2,5)", array -> array.getArray(2, 5));
        add(calls, "getArray(0,1)", array -> array.getArray(0, 1));
        add(calls, "getArray(1,0)", array -> array.getArray(1, 0));
        add(calls, "getArray(4,1)", array -> array.getArray(4, 1));
        add(calls, "getArray(emptyMap)", array -> array.getArray(Map.of()));
        add(calls, "getArray(map)", array -> array.getArray(Map.of("int4", Integer.class)));
        add(calls, "getBaseTypeName", array -> array.getBaseTypeName());
        add(calls, "getBaseType", array -> array.getBaseType());
        add(calls, "toString", array -> array.toString());
        add(calls, "getResultSet()", array -> describe(array.getResultSet()));
        add(calls, "getResultSet(2,2)", array -> describe(array.getResultSet(2, 2)));
        add(calls, "getResultSet(0,1)", array -> describe(array.getResultSet(0, 1)));
        add(calls, "getResultSet(emptyMap)",
                array -> describe(array.getResultSet(Map.of())));
        add(calls, "free;getArray", array -> {
            array.free();
            return array.getArray();
        });
        add(calls, "free;toString", array -> {
            array.free();
            return array.toString();
        });
        add(calls, "free;free", array -> {
            array.free();
            array.free();
            return "ok";
        });
        add(calls, "free;getBaseTypeName", array -> {
            array.free();
            return array.getBaseTypeName();
        });
        return calls;
    }

    private static void add(Map<String, AccessCall> calls, String id, Call call) {
        if (calls.put(id, new AccessCall(id, call)) != null) {
            throw new IllegalStateException("duplicate call " + id);
        }
    }
}