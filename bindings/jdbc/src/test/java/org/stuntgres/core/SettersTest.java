package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrowsExactly;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.ByteArrayInputStream;
import java.io.InputStream;
import java.io.StringReader;
import java.math.BigDecimal;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.Types;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TimeZone;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

@UnitTest
class SettersTest {
    private static final List<Pair> PAIRS = List.of(
            new Pair("UTC", "default"),
            new Pair("UTC", "unspecified"),
            new Pair("Europe/Warsaw", "default"),
            new Pair("Europe/Warsaw", "unspecified"));
    private static final String RUNTIME_ASSIGNMENT =
            "structural assignment, real-runtime observation pending at JDBC-LOB-03C-JDBC";
    private static final Set<String> SETTINGS = Set.of("*", "default", "unspecified");
    private static final Set<String> ZONES = Set.of("*", "UTC", "Europe/Warsaw");
    private static final Pattern ERROR = Pattern.compile(
            "![A-Za-z_$][A-Za-z0-9_$]*\\|([A-Z0-9]{5}|-)");
    private static final Pattern OID = Pattern.compile("0|[1-9][0-9]*");

    private record Pair(String zone, String setting) { }

    private record Selector(String setting, String zone) { }

    private record Row(int line, List<String> cells, String id) {
        private Row {
            cells = List.copyOf(cells);
        }
    }

    private record Execution(Row row, String id, Pair pair) { }

    private record IdPair(String id, Pair pair) { }

    private record Allocation(Set<Row> rows, Set<String> ids, Set<Execution> executions) {
        private Allocation {
            rows = Set.copyOf(rows);
            ids = Set.copyOf(ids);
            executions = Set.copyOf(executions);
        }
    }

    /**
     * Runs every recorded case of set.tsv: the case id (column 1) names a call of
     * SetterCases; the row gives the property stringtype and the default zone it holds for
     * ("*" for all), then the OID and the text of the parameter, or the exception.
     */
    @Test
    void recordedCases() throws Exception {
        List<Row> rows = recordedRows();
        Allocation all = allocate(rows);
        Row runtimeRow = witness(995, "setBlob(InputStream)", "!PSQLException|25P01", "setter");
        assertEquals(runtimeRow, rows.get(993), RUNTIME_ASSIGNMENT);
        assertEquals(1L, rows.stream().filter(r -> r.id().equals(runtimeRow.id())).count(),
                RUNTIME_ASSIGNMENT);
        Allocation runtime = new Allocation(Set.of(runtimeRow), Set.of(runtimeRow.id()), Set.of(
                new Execution(runtimeRow, runtimeRow.id(), new Pair("UTC", "default")),
                new Execution(runtimeRow, runtimeRow.id(), new Pair("UTC", "unspecified")),
                new Execution(runtimeRow, runtimeRow.id(), new Pair("Europe/Warsaw", "default")),
                new Execution(runtimeRow, runtimeRow.id(),
                        new Pair("Europe/Warsaw", "unspecified"))));
        Allocation unit = allocate(rows.stream().filter(r -> !r.equals(runtimeRow)).toList());
        assertAllocation(all, 4088, 3299, 12922, List.of(3299L, 3299L, 3299L, 3025L), "A");
        assertAllocation(unit, 4087, 3298, 12918, List.of(3298L, 3298L, 3298L, 3024L), "S");
        assertAllocation(runtime, 1, 1, 4, List.of(1L, 1L, 1L, 1L), RUNTIME_ASSIGNMENT);
        assertPartition(all.rows(), unit.rows(), runtime.rows(), "physical rows");
        assertPartition(all.ids(), unit.ids(), runtime.ids(), "decoded IDs");
        assertPartition(all.executions(), unit.executions(), runtime.executions(), "executions");
        assertSelectors(rows, all.ids());
        assertEquals(witness(996, "setClob(Reader)",
                "!SQLFeatureNotSupportedException|0A000", "setter"), rows.get(994));
        assertEquals(witness(997, "setNClob(Reader)",
                "!SQLFeatureNotSupportedException|0A000", "setter"), rows.get(995));
        assertEquals(witness(998, "setBlob(null Blob)", "26", "\\N"), rows.get(996));
        assertEquals(witness(999, "setClob(null Clob)", "26", "\\N"), rows.get(997));
        assertArrayEquals(new String[] {"UTC", "Europe/Warsaw"}, Matrix.JVM_ZONES);

        List<String> failures = new ArrayList<>();
        Set<Row> visitedRows = new HashSet<>();
        Set<String> visitedIds = new HashSet<>();
        Set<Execution> visitedExecutions = new HashSet<>();
        Set<IdPair> visitedIdPairs = new HashSet<>();
        int observed = 0;
        int mismatches = 0;
        for (String jvm : Matrix.JVM_ZONES) {
            TimeZone zone = TimeZone.getTimeZone(jvm);
            SetterCases cases = new SetterCases(zone);
            assertFalse(cases.cases.containsKey(runtimeRow.id()), RUNTIME_ASSIGNMENT);
            assertFalse(cases.cases.containsValue(null), "null callable in " + jvm);
            assertEquals(3298, cases.cases.size(), "registry ID count in " + jvm
                    + "; missing " + difference(unit.ids(), cases.cases.keySet())
                    + "; unexpected " + difference(cases.cases.keySet(), unit.ids()));
            assertEquals(unit.ids(), cases.cases.keySet(), "registry IDs in " + jvm);
            for (Row row : rows) {
                if (row.equals(runtimeRow)) {
                    continue; // Exact structural R assignment above, not a unit observation.
                }
                for (Pair pair : PAIRS) {
                    if (!pair.zone().equals(jvm) || !applies(row, pair)) {
                        continue;
                    }
                    String setting = pair.setting();
                    SetterCases.Call call = cases.cases.get(row.id());
                    assertNotNull(call, "unassigned S row " + row.line() + ": " + row.id());
                    boolean unspecified = setting.equals("unspecified");
                    SetterCalls calls = new SetterCalls(
                            new ConversionContext(zone, Matrix.LOOKUP, unspecified, false));
                    String actual;
                    try {
                        call.set(calls, 1, calls);
                        actual = calls.value.oid() + "\t" + TestData.escape(calls.value.text());
                    } catch (Exception e) {
                        actual = Repr.error(e);
                    }
                    observed++;
                    visitedRows.add(row);
                    visitedIds.add(row.id());
                    Execution execution = new Execution(row, row.id(), pair);
                    assertTrue(visitedExecutions.add(execution), "duplicate visit " + execution);
                    assertTrue(visitedIdPairs.add(new IdPair(row.id(), pair)),
                            "duplicate ID/pair visit " + execution);
                    String problem;
                    try {
                        problem = compare(row.cells().get(3), row.cells().get(4), actual);
                    } catch (RuntimeException e) {
                        problem = "invalid observed outcome " + actual + ": " + e;
                    }
                    if (problem != null) {
                        mismatches++;
                        if (failures.size() < 25) {
                            failures.add("line " + row.line() + ": " + row.cells().get(0)
                                    + " (stringtype " + setting + ", jvm " + jvm + "): " + problem);
                        }
                    }
                }
            }
        }
        assertEquals(12918, observed, "attempted S observations, not successful comparisons");
        assertEquals(unit.rows(), visitedRows, "actually exercised physical S rows");
        assertEquals(unit.ids(), visitedIds, "actually exercised decoded S IDs");
        assertEquals(unit.executions(), visitedExecutions, "actually exercised S executions");
        assertAllocation(new Allocation(visitedRows, visitedIds, visitedExecutions),
                4087, 3298, 12918, List.of(3298L, 3298L, 3298L, 3024L), "observed S");
        assertEquals(12918, visitedIdPairs.size(), "unique observed S ID/pairs");
        assertEquals(0, mismatches, "cases of set.tsv that differ (first 25):\n"
                + String.join("\n", failures));
    }

    /** Direct literal witnesses from JDBC-TYPES 8.1/8.8/8.9 and recorded set.tsv. */
    @Test
    void featureSmoke() throws Exception {
        for (String jvm : List.of("UTC", "Europe/Warsaw")) {
            TimeZone zone = TimeZone.getTimeZone(jvm);
            SetterCases cases = new SetterCases(zone);
            assertFalse(cases.cases.containsKey("setBlob(InputStream)"), RUNTIME_ASSIGNMENT);
            for (Pair pair : PAIRS) {
                if (!pair.zone().equals(jvm)) {
                    continue;
                }
                boolean unspecified = pair.setting().equals("unspecified");
                int stringOid = unspecified ? 0 : 1043;
                SetterCalls calls = new SetterCalls(
                        new ConversionContext(zone, Matrix.LOOKUP, unspecified, false));
                for (String id : List.of("setBlob(null Blob)", "setClob(null Clob)")) {
                    SetterCases.Call call = cases.cases.get(id);
                    assertNotNull(call, "required actual overload " + id);
                    call.set(calls, 1, calls);
                    assertValue(26, null, 0, null, calls.value);
                }
                calls.setInt(1, 1);
                assertValue(23, "1", 0, new byte[] {0x31}, calls.value);
                calls.setString(1, "abc");
                assertValue(stringOid, "abc", 0, new byte[] {0x61, 0x62, 0x63}, calls.value);
                calls.setObject(1, 3.99d, Types.INTEGER);
                assertValue(23, "3", 0, new byte[] {0x33}, calls.value);
                calls.setObject(1, new BigDecimal("1.555"), Types.NUMERIC, 2);
                assertValue(1700, "1.56", 0, new byte[] {0x31, 0x2e, 0x35, 0x36}, calls.value);

                assertEquals("0A000",
                        assertThrowsExactly(SQLFeatureNotSupportedException.class,
                                () -> calls.setNString(1, "abc")).getSQLState());
                try (StringReader reader = new StringReader("abc")) {
                    assertEquals("0A000",
                            assertThrowsExactly(SQLFeatureNotSupportedException.class,
                                    () -> calls.setClob(1, reader)).getSQLState());
                    assertEquals("0A000",
                            assertThrowsExactly(SQLFeatureNotSupportedException.class,
                                    () -> calls.setNClob(1, reader)).getSQLState());
                }
                assertEquals("42846", assertThrowsExactly(PSQLException.class,
                        () -> calls.setObject(1, 2, Types.BOOLEAN)).getSQLState());
                assertEquals("22007", assertThrowsExactly(PSQLException.class,
                        () -> calls.setObject(1, "abc", Types.DATE)).getSQLState());

                byte[] source = {0x61, 0, (byte) 0xff};
                calls.setBytes(1, source);
                ParamValue retainedBytes = calls.value;
                byte[] expectedBytes = {0x5c, 0x78, 0x36, 0x31, 0x30, 0x30, 0x66, 0x66};
                assertValue(17, "\\x6100ff", 0, expectedBytes, retainedBytes);
                byte[] first = retainedBytes.bytes();
                source[0] = 0;
                first[0] = 0;
                byte[] second = retainedBytes.bytes();
                assertNotSame(first, second);
                assertArrayEquals(expectedBytes, second);
                assertValue(17, "\\x6100ff", 0, expectedBytes, retainedBytes);

                calls.setString(1, "a\0b");
                assertValue(stringOid, "a\0b", 1, new byte[] {0x61, 0, 0x62}, calls.value);
                // This setter accepts the parameter; the real server owns any rejection.
                byte[] streamSource = {0x61, 0x62, 0x63};
                try (TrackingInput input = new TrackingInput(streamSource)) {
                    calls.setBinaryStream(1, input, 2);
                    ParamValue retainedStream = calls.value;
                    byte[] expectedStream = {0x5c, 0x78, 0x36, 0x31, 0x36, 0x32};
                    assertValue(17, "\\x6162", 0, expectedStream, retainedStream);
                    assertEquals('c', input.read(), "bounded stream leaves the next byte unread");
                    assertFalse(input.closed, "setter must not close its caller's stream");
                    calls.setInt(1, 1);
                    streamSource[0] = 0;
                    streamSource[1] = 0;
                    assertValue(17, "\\x6162", 0, expectedStream, retainedStream);
                    assertFalse(input.closed, "retained parameter has no stream ownership");
                }
                assertValue(17, "\\x6100ff", 0, expectedBytes, retainedBytes);
            }
        }
    }

    private static void assertValue(int oid, String text, int format, byte[] bytes,
            ParamValue actual) {
        assertNotNull(actual, "actual converted parameter");
        assertEquals(oid, actual.oid());
        assertEquals(text, actual.text());
        assertEquals(format, actual.format());
        if (bytes == null) {
            assertNull(actual.bytes());
        } else {
            assertArrayEquals(bytes, actual.bytes());
        }
    }

    private static final class TrackingInput extends ByteArrayInputStream {
        private boolean closed;

        private TrackingInput(byte[] source) {
            super(source);
        }

        @Override
        public void close() {
            closed = true;
        }
    }

    private static List<Row> recordedRows() throws Exception {
        String[] header = {"case", "stringtype", "jvm", "oid", "text"};
        assertArrayEquals(header, TestData.header("set.tsv"), "immutable schema");
        List<String[]> data = TestData.rows("set.tsv");
        byte[] bytes;
        try (InputStream in = TestData.class.getResourceAsStream("set.tsv")) {
            assertNotNull(in, "sole promoted set.tsv resource");
            bytes = in.readAllBytes();
        }
        assertEquals(294269, bytes.length, "immutable set.tsv byte count");
        assertEquals("8c020c06e7aab837bac164c3b692408aa74a5c88bc704abac80fdf3ac3a69852",
                HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(bytes)),
                "immutable set.tsv custody");
        List<String> physical = new String(bytes, StandardCharsets.UTF_8).lines().toList();
        assertEquals(4089, physical.size(), "original physical line count including header");
        assertEquals("#case\tstringtype\tjvm\toid\ttext", physical.get(0));
        assertEquals(4088, data.size(), "all original data rows");
        List<Row> rows = new ArrayList<>();
        for (int i = 0; i < data.size(); i++) {
            String[] cells = data.get(i);
            int line = i + 2;
            assertEquals(5, cells.length, "schema at physical line " + line);
            assertArrayEquals(physical.get(i + 1).split("\t", -1), cells,
                    "raw cells at physical line " + line);
            for (String cell : cells) {
                assertEscapes(cell, line);
            }
            String id = TestData.unescape(cells[0]);
            assertNotNull(id, "decoded ID at physical line " + line);
            assertFalse(id.isEmpty(), "empty decoded ID at physical line " + line);
            assertTrue(SETTINGS.contains(cells[1]),
                    "stringtype at physical line " + line);
            assertTrue(ZONES.contains(cells[2]),
                    "zone at physical line " + line);
            if (cells[3].startsWith("!")) {
                assertTrue(ERROR.matcher(cells[3]).matches(),
                        "error form at physical line " + line);
                assertTrue(cells[4].equals("setter") || cells[4].equals("server"),
                        "error stage at physical line " + line);
            } else {
                assertTrue(OID.matcher(cells[3]).matches(),
                        "OID form at physical line " + line);
                Integer.parseUnsignedInt(cells[3]);
            }
            rows.add(new Row(line, List.of(cells), id));
        }
        return List.copyOf(rows);
    }

    private static void assertEscapes(String cell, int line) {
        if (cell.equals("\\N")) {
            return;
        }
        for (int i = 0; i < cell.length(); i++) {
            if (cell.charAt(i) != '\\') {
                continue;
            }
            assertTrue(++i < cell.length(), "unfinished escape at physical line " + line);
            char escape = cell.charAt(i);
            if (escape == 'u') {
                assertTrue(i + 4 < cell.length(), "short unicode escape at line " + line);
                for (int end = i + 4; i < end;) {
                    char digit = cell.charAt(++i);
                    assertTrue((digit >= '0' && digit <= '9')
                            || (digit >= 'a' && digit <= 'f') || (digit >= 'A' && digit <= 'F'),
                            "nonhex unicode escape at line " + line);
                }
            } else {
                assertTrue(escape == '\\' || escape == 't' || escape == 'n' || escape == 'r',
                        "unknown escape at physical line " + line);
            }
        }
    }

    private static Row witness(int line, String id, String oid, String text) {
        return new Row(line, List.of(id, "*", "*", oid, text), id);
    }

    private static boolean applies(Row row, Pair pair) {
        String setting = row.cells().get(1);
        String zone = row.cells().get(2);
        return (setting.equals("*") || setting.equals(pair.setting()))
                && (zone.equals("*") || zone.equals(pair.zone()))
                && !(pair.setting().equals("unspecified") && !zone.equals("*")
                        && !pair.zone().equals("UTC"));
    }

    private static Allocation allocate(List<Row> input) {
        Set<Row> rows = new HashSet<>();
        Set<String> ids = new HashSet<>();
        Set<Execution> executions = new HashSet<>();
        Set<IdPair> idPairs = new HashSet<>();
        for (Row row : input) {
            assertTrue(rows.add(row), "duplicate physical row identity " + row);
            ids.add(row.id());
            int applicable = 0;
            for (Pair pair : PAIRS) {
                if (applies(row, pair)) {
                    applicable++;
                    Execution execution = new Execution(row, row.id(), pair);
                    assertTrue(executions.add(execution), "duplicate execution " + execution);
                    assertTrue(idPairs.add(new IdPair(row.id(), pair)),
                            "duplicate decoded ID/pair " + execution);
                }
            }
            assertTrue(applicable > 0, "zero-applicability row " + row);
        }
        return new Allocation(rows, ids, executions);
    }

    private static void assertAllocation(Allocation allocation, int rows, int ids, int executions,
            List<Long> pairCounts, String name) {
        assertEquals(rows, allocation.rows().size(), name + " rows");
        assertEquals(ids, allocation.ids().size(), name + " decoded IDs");
        assertEquals(executions, allocation.executions().size(), name + " executions");
        List<Long> actual = PAIRS.stream().map(pair -> allocation.executions().stream()
                .filter(execution -> execution.pair().equals(pair)).count()).toList();
        assertEquals(pairCounts, actual, name + " ordered per-pair executions");
    }

    private static <T> Set<T> difference(Set<T> left, Set<T> right) {
        Set<T> result = new HashSet<>(left);
        result.removeAll(right);
        return result;
    }

    private static <T> void assertPartition(Set<T> all, Set<T> unit, Set<T> runtime, String name) {
        Set<T> overlap = new HashSet<>(unit);
        overlap.retainAll(runtime);
        assertTrue(overlap.isEmpty(), "S/R disjoint " + name);
        Set<T> union = new HashSet<>(unit);
        union.addAll(runtime);
        assertEquals(all, union, "A = S union R for " + name + "; " + RUNTIME_ASSIGNMENT);
    }

    private static void assertSelectors(List<Row> rows, Set<String> allIds) {
        Map<Selector, Set<String>> groups = new HashMap<>();
        Map<String, Integer> multiplicities = new HashMap<>();
        for (Row row : rows) {
            Selector selector = new Selector(row.cells().get(1), row.cells().get(2));
            assertTrue(groups.computeIfAbsent(selector, key -> new HashSet<>()).add(row.id()),
                    "duplicate decoded ID in selector group " + row);
            multiplicities.merge(row.id(), 1, Integer::sum);
        }
        Map<Selector, Integer> expected = Map.of(
                new Selector("*", "*"), 2784,
                new Selector("default", "*"), 241,
                new Selector("unspecified", "*"), 241,
                new Selector("default", "UTC"), 274,
                new Selector("default", "Europe/Warsaw"), 274,
                new Selector("unspecified", "UTC"), 274);
        assertEquals(expected.keySet(), groups.keySet(), "exact selector groups");
        expected.forEach((selector, count) ->
                assertEquals(count.intValue(), groups.get(selector).size(), selector.toString()));
        Set<String> wildcard = groups.get(new Selector("*", "*"));
        Set<String> paired = groups.get(new Selector("default", "*"));
        Set<String> tripled = groups.get(new Selector("default", "UTC"));
        assertEquals(paired, groups.get(new Selector("unspecified", "*")));
        assertEquals(tripled, groups.get(new Selector("default", "Europe/Warsaw")));
        assertEquals(tripled, groups.get(new Selector("unspecified", "UTC")));
        Set<String> union = new HashSet<>(wildcard);
        for (String id : paired) {
            assertTrue(union.add(id), "overlapping wildcard/paired ID " + id);
        }
        for (String id : tripled) {
            assertTrue(union.add(id), "overlapping wildcard/paired/tripled ID " + id);
        }
        assertEquals(allIds, union, "complete selector ID union");
        Map<Integer, Long> distribution = new HashMap<>();
        multiplicities.values().forEach(count -> distribution.merge(count, 1L, Long::sum));
        assertEquals(Map.of(1, 2784L, 2, 241L, 3, 274L), distribution,
                "exact decoded ID row multiplicities");
    }

    /** Returns null when the outcome agrees with the recorded row, else a description. */
    private static String compare(String oid, String text, String actual) {
        String want;
        if (oid.startsWith("!") && text.equals("server")) {
            // the server rejects the value: the setter itself must accept it
            return actual.startsWith("!") ? "expected a parameter but was " + actual : null;
        } else if (oid.equals("!ArrayIndexOutOfBoundsException|-")) {
            want = "!PSQLException|22007";       // pgjdbc fails with an unchecked exception
        } else if (oid.startsWith("!")) {
            want = oid;
        } else if (text.startsWith("?")) {
            // the text is not observable through pgjdbc (binary transfer): only the OID
            return actual.startsWith(oid + "\t") ? null
                    : "expected OID " + oid + " but was " + actual;
        } else {
            want = oid + "\t" + text;
            if ((oid.equals("700") || oid.equals("701")) && !actual.startsWith("!")
                    && !text.equals("\\N")) {
                // Float.toString and Double.toString differ between JDK versions
                String[] got = actual.split("\t");
                boolean same = got[0].equals(oid) && (oid.equals("700")
                        ? Float.compare(Float.parseFloat(got[1]), Float.parseFloat(text)) == 0
                        : Double.compare(Double.parseDouble(got[1]), Double.parseDouble(text)) == 0);
                return same ? null : "expected " + want + " but was " + actual;
            }
        }
        return want.equals(actual) ? null : "expected " + want + " but was " + actual;
    }
}
