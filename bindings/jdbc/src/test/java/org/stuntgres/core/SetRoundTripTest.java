package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TimeZone;
import java.util.TreeSet;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/**
 * Runs set.tsv through a real PreparedStatement: the parameter type and the text read
 * back for every row of the default stringtype and the JVM zone, and one INSERT-and-
 * read-back case per setter family (design section 12).
 */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class SetRoundTripTest {
    /** The one row whose read-back is not the recorded text (D1). */
    private static final String LONE_SURROGATE = "setString(\\ud83d)";
    /** The one row that has no SetterCases call (D6). */
    private static final String NO_CASE_ID = "setBlob(InputStream)";

    /**
     * The mirrored value classes of the recording, by their selected case count in the
     * wildcard selector groups that hold for every JVM zone. pgjdbc only recognizes its
     * own {@code org.postgresql} value classes, so a case that passes one of the driver's
     * mirrored values cannot run in reference mode (design section 13.2); the reference
     * leg excludes exactly these rows, fail-closed.
     */
    private static final Map<String, Integer> MIRRORED_ANY = Map.ofEntries(
            Map.entry("PGobject", 51),
            Map.entry("PGInterval", 40),
            Map.entry("PGTime", 47),
            Map.entry("PGTimestamp", 62),
            Map.entry("PGmoney", 2),
            Map.entry("PGpoint", 40),
            Map.entry("PGbox", 1),
            Map.entry("PGcircle", 1),
            Map.entry("PGline", 1),
            Map.entry("PGlseg", 1),
            Map.entry("PGpath", 1),
            Map.entry("PGpolygon", 1));

    /** The extra mirrored rows of either recorded JVM zone group (they are identical). */
    private static final Map<String, Integer> MIRRORED_ZONED = Map.of(
            "PGTime", 19,
            "PGTimestamp", 61);

    /** Returns the expected reference-mode exclusion counts for the JVM zone of the run. */
    private static Map<String, Integer> expectedMirrored(String zoneId) {
        Map<String, Integer> counts = new HashMap<>(MIRRORED_ANY);
        if (Arrays.asList(Matrix.JVM_ZONES).contains(zoneId)) {
            MIRRORED_ZONED.forEach((name, count) -> counts.merge(name, count, Integer::sum));
        }
        return counts;
    }

    // type, SetterCases id, recorded read-back, table
    private static final String[][] INSERT_CASES = {
        {"int4", "setInt(0)", "0", "stmt94_int4"},
        {"numeric", "setBigDecimal(1.50)", "1.50", "stmt94_numeric"},
        {"text", "setString(abc)", "abc", "stmt94_text"},
        {"bytea", "setBytes(616263)", "\\x616263", "stmt94_bytea"},
        {"date", "setDate(valueOf 2020-01-02)", "2020-01-02", "stmt94_date"},
        {"timestamptz", "setObject(OffsetDateTime 2020-01-02T10:11:12Z)",
            "2020-01-02 10:11:12+00", "stmt94_timestamptz"},
        {"uuid", "setObject(UUID)", "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", "stmt94_uuid"},
        {"int4[]", "setArray(int4 {1,2,3})", "{1,2,3}", "stmt94_int4_array"}};

    @BeforeAll
    static void createUserTypes(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            RoundTrip.createUserTypes(connection);
        }
    }

    @Test
    void recordedCases(TestDatabase db) throws Exception {
        List<String[]> rows = TestData.rows("set.tsv");
        TimeZone zone = TimeZone.getDefault();
        String zoneId = zone.getID();
        SetterCases cases = new SetterCases(zone);
        int ran = 0;
        int readBacks = 0;
        int surrogateRows = 0;
        Mismatches mismatches = new Mismatches();
        Set<String> skipped = new TreeSet<>();
        Map<String, Integer> excluded = new HashMap<>();
        try (Connection connection = db.connect();
                Catalog catalog = new Catalog(connection)) {
            update(connection, "SET TimeZone TO 'UTC'");
            ConversionContext context = new ConversionContext(zone, catalog, false, false);
            for (int index = 0; index < rows.size(); index++) {
                String[] row = rows.get(index);
                int line = index + 2;
                String id = TestData.unescape(row[0]);
                String stringtype = row[1];
                String jvm = row[2];
                String oidCell = row[3];
                String textCell = row[4];
                if (!stringtype.equals("*") && !stringtype.equals("default")) {
                    continue;                       // default stringtype
                }
                if (!jvm.equals("*") && !jvm.equals(zoneId)) {
                    continue;                       // JVM zone of the run
                }
                SetterCases.Call call = cases.cases.get(id);
                if (call == null) {
                    skipped.add(id);                // D6
                    continue;
                }
                String mirrored = mirroredClass(id);
                if (mirrored != null && Mode.current() == Mode.REFERENCE) {
                    excluded.merge(mirrored, 1, Integer::sum);
                    continue;                       // D10, design section 13.2
                }
                ran++;
                boolean accepted = true;
                try (PreparedStatement statement =
                        connection.prepareStatement("SELECT pg_typeof(?)::oid")) {
                    JdbcSetterCalls calls = new JdbcSetterCalls(context, statement);
                    try {
                        call.set(calls, 1, calls);
                    } catch (Exception failure) {   // the setter rejected the value
                        accepted = false;
                        if (textCell.equals("setter")) {
                            compare(mismatches, line, id, "setter", expectedError(oidCell),
                                    Repr.error(failure));
                        } else {
                            compare(mismatches, line, id, "setter", "an accepted parameter",
                                    Repr.error(failure));
                        }
                    }
                    if (accepted) {
                        if (textCell.equals("setter")) {
                            // pgjdbc binds streams lazily: its recorded client-side error
                            // surfaces at execute instead of in the setter call (D11).
                            try {
                                statement.executeQuery().close();
                                compare(mismatches, line, id, "setter",
                                        expectedError(oidCell), "an accepted parameter");
                            } catch (SQLException failure) {
                                compare(mismatches, line, id, "setter",
                                        expectedError(oidCell), Repr.error(failure));
                            }
                        } else if (textCell.equals("server")) {
                            try {
                                statement.executeQuery().close();
                                compare(mismatches, line, id, "server", expectedError(oidCell),
                                        "no error");
                            } catch (SQLException failure) {
                                compare(mismatches, line, id, "server", expectedError(oidCell),
                                        Repr.error(failure));
                            }
                        } else if (oidCell.equals("0")) {
                            try {
                                statement.executeQuery().close();
                                compare(mismatches, line, id, "pg_typeof",
                                        "!PSQLException|42P18", "a row");
                            } catch (SQLException failure) {
                                compare(mismatches, line, id, "pg_typeof",
                                        "!PSQLException|42P18", Repr.error(failure));
                            }
                        } else {
                            try (ResultSet result = statement.executeQuery()) {
                                assertTrue(result.next(),
                                        () -> "set.tsv:" + line + " pg_typeof");
                                compare(mismatches, line, id, "pg_typeof",
                                        Integer.toString(catalog.expectedOid(oidCell)),
                                        Integer.toString(result.getInt(1)));
                            } catch (SQLException failure) {
                                compare(mismatches, line, id, "pg_typeof",
                                        Integer.toString(catalog.expectedOid(oidCell)),
                                        Repr.error(failure));
                            }
                        }
                    }
                }
                if (accepted && !textCell.startsWith("?")
                        && (oidCell.equals("25") || oidCell.equals("1043")
                                || oidCell.equals("0"))) {
                    readBack(connection, context, call, line, id, textCell, mismatches);
                    readBacks++;
                    if (id.equals(LONE_SURROGATE)) {
                        surrogateRows++;
                    }
                }
            }
        }
        assertTrue(ran >= 2500, "set.tsv rows run: " + ran);
        assertTrue(readBacks >= 350, "set.tsv read-back rows: " + readBacks);
        if (Mode.current() == Mode.REFERENCE) {
            assertEquals(expectedMirrored(zoneId), excluded,
                    "set.tsv rows excluded from reference mode (mirrored value classes)");
        } else {
            assertTrue(excluded.isEmpty(), "mirrored value classes run outside reference mode");
        }
        assertEquals(Set.of(NO_CASE_ID), skipped, "set.tsv rows without a SetterCases case");
        assertEquals(1, surrogateRows, "rows that take the lone-surrogate expectation");
        assertEquals(0, mismatches.count, () -> mismatches.count
                + " differing observations (first " + mismatches.lines.size() + "):\n"
                + String.join("\n", mismatches.lines));
    }

    @Test
    void insertAndReadBack(TestDatabase db) throws Exception {
        TimeZone zone = TimeZone.getDefault();
        SetterCases cases = new SetterCases(zone);
        ConversionContext context = new ConversionContext(zone, Matrix.LOOKUP, false, false);
        try (Connection connection = db.connect()) {
            update(connection, "SET TimeZone TO 'UTC'");
            for (String[] witness : INSERT_CASES) {
                String type = witness[0];
                String caseId = witness[1];
                String expected = witness[2];
                String table = witness[3];
                update(connection, "CREATE TEMP TABLE " + table + " (v " + type + ")");
                SetterCases.Call call = cases.cases.get(caseId);
                assertNotNull(call, () -> "set.tsv case " + caseId);
                try (PreparedStatement statement = connection.prepareStatement(
                        "INSERT INTO " + table + " (v) VALUES (?)"
                        + " RETURNING COALESCE(v::text, 'NULL')")) {
                    JdbcSetterCalls calls = new JdbcSetterCalls(context, statement);
                    call.set(calls, 1, calls);
                    try (ResultSet result = statement.executeQuery()) {
                        assertTrue(result.next(), caseId);
                        assertEquals(expected, result.getString(1), type + " read back");
                        assertFalse(result.next(), caseId + " returned more than one row");
                    }
                }
            }
        }
    }

    /** Returns the mirrored value class the case passes first, or null. */
    private static String mirroredClass(String id) {
        int open = id.indexOf('(');
        if (open < 0) {
            return null;
        }
        int end = id.indexOf(',', open);
        int close = id.indexOf(')', open);
        if (end < 0 || (close >= 0 && close < end)) {
            end = close;
        }
        String first = id.substring(open + 1, end < 0 ? id.length() : end).trim();
        int space = first.indexOf(' ');
        String token = space < 0 ? first : first.substring(0, space);
        return MIRRORED_ANY.containsKey(token) ? token : null;
    }

    private static String expectedError(String cell) {
        return Mode.current() == Mode.REFERENCE ? cell : Matrix.expected(cell);
    }

    private static void readBack(Connection connection, ConversionContext context,
            SetterCases.Call call, int line, String id, String textCell, Mismatches mismatches)
            throws SQLException {
        try (PreparedStatement statement = connection.prepareStatement("SELECT ?::text")) {
            JdbcSetterCalls calls = new JdbcSetterCalls(context, statement);
            try {
                call.set(calls, 1, calls);
                try (ResultSet result = statement.executeQuery()) {
                    assertTrue(result.next(), () -> "set.tsv:" + line + " read back");
                    String got = result.getString(1);
                    boolean wasNull = result.wasNull();
                    if (textCell.equals("\\N")) {
                        compare(mismatches, line, id, "read back", "SQL NULL",
                                got == null && wasNull ? "SQL NULL" : "a value");
                    } else {
                        String expected = id.equals(LONE_SURROGATE)
                                ? "a?b"                  // D1, ref/setters-UTC-UTC-default.tsv:2075
                                : TestData.unescape(textCell);
                        compare(mismatches, line, id, "read back", expected, got);
                    }
                }
            } catch (Exception failure) {
                compare(mismatches, line, id, "read back", "the row text",
                        Repr.error(failure));
            }
        }
    }

    /** Records one differing observation; values are shown in their escaped cell form. */
    private static void compare(Mismatches sink, int line, String id, String phase,
            String expected, String actual) {
        if (expected.equals(actual)) {
            return;
        }
        sink.add("set.tsv:" + line + ": " + TestData.escape(id) + " [" + phase + "] expected "
                + TestData.escape(expected) + " but was " + TestData.escape(actual));
    }

    /** The user types of the recording (types-user.tsv), resolved once to live OIDs. */
    private static final class Catalog implements TypeLookup, AutoCloseable {
        private final PreparedStatement oidOfName;            // SELECT to_regtype(?)::oid
        private final Map<String, Integer> liveByName = new HashMap<>();
        private final Map<String, Integer> liveArrayByName = new HashMap<>();
        private final Map<Integer, String> recordedNames = new HashMap<>();   // oid -> name

        Catalog(Connection connection) throws SQLException {
            oidOfName = connection.prepareStatement("SELECT to_regtype(?)::oid");
            for (String[] row : TestData.rows("types-user.tsv")) {
                recordedNames.put(Integer.parseInt(row[1]), row[0]);
            }
            for (String name : new LinkedHashSet<>(recordedNames.values())) {
                // D2a: resolved before the row loop. The recording spells quoted names
                // ("s2"."color") and the setter cases write them bare (s2.color).
                int live = query(name);
                int liveArray = query(name + "[]");
                liveByName.put(name, live);
                liveArrayByName.put(name, liveArray);
                String bare = name.replace("\"", "");
                if (!bare.equals(name)) {
                    liveByName.put(bare, live);
                    liveArrayByName.put(bare, liveArray);
                }
            }
        }

        /** NULL (unknown name) and an unparsable name both answer 0; Matrix.LOOKUP then wins. */
        private int query(String name) {
            try {
                oidOfName.setString(1, name);
                try (ResultSet result = oidOfName.executeQuery()) {
                    assertTrue(result.next(), () -> "to_regtype did not answer for " + name);
                    String oid = result.getString(1);
                    return oid == null ? 0 : Integer.parseInt(oid);
                }
            } catch (SQLException unparsable) {
                return 0;
            }
        }

        @Override
        public PgType byOid(int oid) throws SQLException {
            return Matrix.LOOKUP.byOid(oid);                      // the recorded fixture types
        }

        @Override
        public int oidByName(String name) throws SQLException {
            Integer live = liveByName.get(name);
            return live != null && live != 0 ? live : Matrix.LOOKUP.oidByName(name);
        }

        @Override
        public int arrayOidByElementName(String elementName) throws SQLException {
            Integer live = liveArrayByName.get(elementName);
            return live != null && live != 0 ? live
                    : Matrix.LOOKUP.arrayOidByElementName(elementName);
        }

        /** The expected OID of a row: a pure map read, never a query inside the row loop. */
        int expectedOid(String cell) {
            int recorded = Integer.parseInt(cell);
            String name = recordedNames.get(recorded);
            if (name == null) {
                return recorded;      // 0 and built-ins (1007, 114, 142, 2950, ...) literal
            }
            int live = liveByName.get(name);
            assertTrue(live != 0, () -> "types-user.tsv name " + name + " (recorded OID "
                    + recorded + ") does not resolve in the test database");
            return live;
        }

        @Override
        public void close() throws SQLException {
            oidOfName.close();
        }
    }

    /** Counts every differing observation; keeps at most MAX_LINES of them for the report. */
    private static final class Mismatches {
        private static final int MAX_LINES = 50;      // RoundTrip.java:25,321
        final List<String> lines = new ArrayList<>();
        int count;

        void add(String line) {
            count++;
            if (lines.size() < MAX_LINES) {
                lines.add(line);
            }
        }
    }
}
