package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.ByteArrayInputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.sql.Blob;
import java.sql.Clob;
import java.sql.Connection;
import java.sql.NClob;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Types;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Properties;
import java.util.Set;
import java.util.TimeZone;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.core.TestData;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

// The LOB literals come from pgjdbc 42.7.13 against PostgreSQL 18.6, recorded in
// .cswd/tmp/JDBC-LOB-03C-JDBC/{probe.out,probe2.out,probe-notes.md}: bytea getBlob and
// getObject(Blob) -> 22003; text and INTEGER admission -> 22023 (also JDBC-TYPES 7.8);
// NClob -> 22023 on every column and NULL; negative stream length -> 22023; a short
// stream stores the bytes read; setBlob(Blob)/setClob(Clob)/setObject store a new OID
// with the same bytes; oid/int8 admit Blob and Clob; NULL oid -> null with wasNull;
// label forms work; setBlob(InputStream) in autocommit -> 25P01. The set.tsv totals are
// JDBC-TYPES 8.9 (A 4088/3299/12922, R 1/1/4); the fixture is read, never copied.
@DatabaseTest
@ReferenceToo
class LobJdbcTest {
    // PgClobTest probes 15/16 (pgjdbc 42.7.13, PostgreSQL 18.6): 6 characters,
    // 10 UTF-8 bytes, and getSubString works in bytes.
    private static final String NON_ASCII = "za\u017c\u00f3\u0142\u0107";
    // Design 5.5 and the copy literals: "abc" = {0x61, 0x62, 0x63}, "xyz" = {0x78, 0x79, 0x7a}.
    private static final byte[] ABC = {0x61, 0x62, 0x63};
    private static final byte[] ABCD = {0x61, 0x62, 0x63, 0x64};
    private static final byte[] AB = {0x61, 0x62};
    private static final byte[] XYZ = {0x78, 0x79, 0x7a};
    private static final Set<String> STRING_TYPES = Set.of("*", "default", "unspecified");
    private static final Set<String> ZONES = Set.of("*", "UTC", "Europe/Warsaw");
    private static final Pattern ERROR = Pattern.compile(
            "!([A-Za-z_$][A-Za-z0-9_$]*)\\|([A-Z0-9]{5}|-)");
    private static final List<Pair> PAIRS = List.of(
            new Pair("UTC", "default"),
            new Pair("UTC", "unspecified"),
            new Pair("Europe/Warsaw", "default"),
            new Pair("Europe/Warsaw", "unspecified"));

    private record Pair(String zone, String stringType) { }

    private record LobRow(int index, String id, String type, String state) { }

    private record Execution(int rowIndex, String id, String zone, String stringType) { }

    private record Allocation(Set<Integer> rows, Set<String> ids, Set<Execution> executions) { }

    @Test
    void setBlobStream(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            conn.setAutoCommit(false);
            ddl(conn, "CREATE TABLE lob_stream (data oid)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_stream (data) VALUES (?)")) {
                ps.setBlob(1, stream("abc"));
                assertEquals(1, ps.executeUpdate());
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery("SELECT data FROM lob_stream")) {
                assertTrue(rows.next());
                assertTrue(rows.getLong(1) > 0L);
                assertFalse(rows.wasNull());
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery("SELECT data FROM lob_stream")) {
                assertTrue(rows.next());
                Blob blob = rows.getBlob(1);
                assertNotNull(blob);
                assertFalse(rows.wasNull());
                assertEquals(3L, blob.length());
                assertArrayEquals(ABC, blob.getBytes(1, 10));
            }
            conn.commit();
        }
    }

    @Test
    void setBlobLength(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            conn.setAutoCommit(false);
            ddl(conn, "CREATE TABLE lob_length (id int4, data oid)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_length (id, data) VALUES (1, ?)")) {
                ps.setBlob(1, stream("abcdef"), 4L);
                assertEquals(1, ps.executeUpdate());
            }
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_length (id, data) VALUES (2, ?)")) {
                ps.setBlob(1, stream("ab"), 10L);
                assertEquals(1, ps.executeUpdate());
            }
            assertArrayEquals(ABCD, blobBytes(conn,
                    "SELECT data FROM lob_length WHERE id = 1", 4L));
            assertArrayEquals(AB, blobBytes(conn,
                    "SELECT data FROM lob_length WHERE id = 2", 2L));
            // probe.out "negative length -> PSQLException|22023": rejected by the setter.
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_length (id, data) VALUES (3, ?)")) {
                assertPsqlState("22023", () -> ps.setBlob(1, stream("abc"), -1L));
            }
            assertEquals(0L, longValue(conn,
                    "SELECT count(*) FROM lob_length WHERE id = 3", "count"));
        }
    }

    @Test
    void setBlobFromBlob(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            conn.setAutoCommit(false);
            ddl(conn, "CREATE TABLE lob_copy (id int4, data oid)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_copy (id, data) VALUES (1, ?)")) {
                ps.setBlob(1, stream("abc"));
                assertEquals(1, ps.executeUpdate());
            }
            long oid1;
            Blob source;
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT data FROM lob_copy WHERE id = 1")) {
                assertTrue(rows.next());
                oid1 = rows.getLong(1);
                source = rows.getBlob(1);
                assertNotNull(source);
            }
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_copy (id, data) VALUES (2, ?)")) {
                ps.setBlob(1, source);
                assertEquals(1, ps.executeUpdate());
            }
            long oid2 = longValue(conn, "SELECT data FROM lob_copy WHERE id = 2", "data");
            assertNotEquals(oid1, oid2);
            assertArrayEquals(ABC, blobBytes(conn,
                    "SELECT data FROM lob_copy WHERE id = 2", 3L));
            assertArrayEquals(ABC, blobBytes(conn,
                    "SELECT data FROM lob_copy WHERE id = 1", 3L));
        }
    }

    @Test
    void setClob(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            conn.setAutoCommit(false);
            ddl(conn, "CREATE TABLE lob_clob (id int4, data oid)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_clob (id, data) VALUES (1, ?)")) {
                ps.setBlob(1, stream(NON_ASCII));
                assertEquals(1, ps.executeUpdate());
            }
            long oid1;
            Clob source;
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT data FROM lob_clob WHERE id = 1")) {
                assertTrue(rows.next());
                oid1 = rows.getLong(1);
                source = rows.getClob(1);
                assertNotNull(source);
            }
            assertEquals(10L, source.length());
            assertEquals(NON_ASCII, source.getSubString(1, 10));
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_clob (id, data) VALUES (2, ?)")) {
                ps.setClob(1, source);
                assertEquals(1, ps.executeUpdate());
            }
            long oid2 = longValue(conn, "SELECT data FROM lob_clob WHERE id = 2", "data");
            assertNotEquals(oid1, oid2);
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT data FROM lob_clob WHERE id = 2")) {
                assertTrue(rows.next());
                Clob target = rows.getClob(1);
                assertNotNull(target);
                assertEquals(NON_ASCII, target.getSubString(1, 10));
            }
        }
    }

    @Test
    void nullValues(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            conn.setAutoCommit(true);
            ddl(conn, "CREATE TABLE lob_nullblob (data oid)");
            ddl(conn, "CREATE TABLE lob_nullclob (data oid)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_nullblob (data) VALUES (?)")) {
                ps.setBlob(1, (Blob) null);
                assertEquals(1, ps.executeUpdate());
            }
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_nullclob (data) VALUES (?)")) {
                ps.setClob(1, (Clob) null);
                assertEquals(1, ps.executeUpdate());
            }
            for (String table : List.of("lob_nullblob", "lob_nullclob")) {
                try (Statement stmt = conn.createStatement();
                        ResultSet rows = stmt.executeQuery("SELECT data FROM " + table)) {
                    assertTrue(rows.next());
                    assertEquals(0L, rows.getLong(1));
                    assertTrue(rows.wasNull());
                    assertNull(rows.getBlob(1));
                    assertTrue(rows.wasNull());
                    assertNull(rows.getClob(1));
                    assertTrue(rows.wasNull());
                }
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery("SELECT NULL::oid AS data")) {
                assertTrue(rows.next());
                assertNull(rows.getBlob(1));
                assertTrue(rows.wasNull());
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery("SELECT 123::oid AS data")) {
                assertTrue(rows.next());
                Blob blob = rows.getBlob(1);
                assertNotNull(blob);
                // PgBlobTest probe 89: construction is lazy; the first read needs a transaction.
                assertPsqlState("25P01", blob::length);
            }
        }
    }

    @Test
    void getObjectClass(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            conn.setAutoCommit(false);
            ddl(conn, "CREATE TABLE lob_class"
                    + " (id int4, data_oid oid, data_int8 int8, data_text text)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_class (id, data_oid, data_text)"
                            + " VALUES (1, ?, 'abc')")) {
                ps.setBlob(1, stream("abc"));
                assertEquals(1, ps.executeUpdate());
            }
            long oid1 = longValue(conn,
                    "SELECT data_oid FROM lob_class WHERE id = 1", "data_oid");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_class (id, data_int8, data_text)"
                            + " VALUES (2, ?, 'abc')")) {
                ps.setLong(1, oid1);
                assertEquals(1, ps.executeUpdate());
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery("SELECT data_oid, data_int8, data_text"
                            + " FROM lob_class ORDER BY id")) {
                assertTrue(rows.next());
                // probe2.out and RsObjectGettersTest.featureColumns: oid and int8 admit Blob and
                // Clob; text and INTEGER are 22023; NClob is 22023 on every column and NULL.
                Blob oidBlob = rows.getObject(1, Blob.class);
                assertNotNull(oidBlob);
                assertArrayEquals(ABC, oidBlob.getBytes(1, 3));
                Clob oidClob = rows.getObject(1, Clob.class);
                assertNotNull(oidClob);
                assertEquals("abc", oidClob.getSubString(1, 3));
                Blob labelBlob = rows.getObject("data_oid", Blob.class);
                assertNotNull(labelBlob);
                assertArrayEquals(ABC, labelBlob.getBytes(1, 3));
                assertPsqlState("22023", () -> rows.getObject(1, NClob.class));
                assertPsqlState("22023", () -> rows.getObject(3, Blob.class));
                assertPsqlState("22023", () -> rows.getObject(3, Clob.class));

                assertTrue(rows.next());
                Blob int8Blob = rows.getObject(2, Blob.class);
                assertNotNull(int8Blob);
                assertArrayEquals(ABC, int8Blob.getBytes(1, 3));
                Clob int8Clob = rows.getObject(2, Clob.class);
                assertNotNull(int8Clob);
                assertEquals("abc", int8Clob.getSubString(1, 3));
                assertPsqlState("22023", () -> rows.getObject(3, Blob.class));
                assertPsqlState("22023", () -> rows.getObject(3, Clob.class));
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT NULL::oid AS o, NULL::text AS t, 7::int4 AS n")) {
                assertTrue(rows.next());
                assertNull(rows.getObject(1, Blob.class));
                assertTrue(rows.wasNull());
                assertPsqlState("22023", () -> rows.getObject(1, NClob.class));
                assertPsqlState("22023", () -> rows.getObject(2, Blob.class));
                assertPsqlState("22023", () -> rows.getObject(3, Blob.class));
                assertPsqlState("22023", () -> rows.getObject(3, Clob.class));
            }
        }
    }

    @Test
    void setObjectBlob(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            conn.setAutoCommit(false);
            ddl(conn, "CREATE TABLE lob_object (id int4, data oid)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_object (id, data) VALUES (1, ?)")) {
                ps.setBlob(1, stream("abc"));
                assertEquals(1, ps.executeUpdate());
            }
            long oid1;
            Blob sourceBlob;
            Clob sourceClob;
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT data FROM lob_object WHERE id = 1")) {
                assertTrue(rows.next());
                oid1 = rows.getLong(1);
                sourceBlob = rows.getBlob(1);
                sourceClob = rows.getClob(1);
                assertNotNull(sourceBlob);
                assertNotNull(sourceClob);
            }
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_object (id, data) VALUES (2, ?)")) {
                ps.setObject(1, sourceBlob);
                assertEquals(1, ps.executeUpdate());
            }
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_object (id, data) VALUES (3, ?)")) {
                ps.setObject(1, stream("xyz"), Types.BLOB);
                assertEquals(1, ps.executeUpdate());
            }
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_object (id, data) VALUES (4, ?)")) {
                ps.setObject(1, sourceClob);
                assertEquals(1, ps.executeUpdate());
            }
            long oid2 = longValue(conn, "SELECT data FROM lob_object WHERE id = 2", "data");
            long oid3 = longValue(conn, "SELECT data FROM lob_object WHERE id = 3", "data");
            long oid4 = longValue(conn, "SELECT data FROM lob_object WHERE id = 4", "data");
            assertEquals(4, Set.of(oid1, oid2, oid3, oid4).size());
            assertArrayEquals(ABC, blobBytes(conn,
                    "SELECT data FROM lob_object WHERE id = 2", 3L));
            assertArrayEquals(XYZ, blobBytes(conn,
                    "SELECT data FROM lob_object WHERE id = 3", 3L));
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT data FROM lob_object WHERE id = 4")) {
                assertTrue(rows.next());
                Clob clob = rows.getClob(1);
                assertNotNull(clob);
                assertEquals("abc", clob.getSubString(1, 3));
            }
        }
    }

    @Test
    void byteaColumn(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT '\\x616263'::bytea AS data")) {
            assertTrue(rows.next());
            // probe.out "bytea.getBlob -> PSQLException|22003": getLong parses the text.
            assertPsqlState("22003", () -> rows.getBlob(1));
            assertPsqlState("22003", () -> rows.getObject(1, Blob.class));
        }
    }

    @Test
    void autocommit(TestDatabase db) throws SQLException {
        List<String[]> rows = TestData.rows("set.tsv");
        assertArrayEquals(new String[] {"case", "stringtype", "jvm", "oid", "text"},
                TestData.header("set.tsv"));
        assertEquals(4088, rows.size());
        String[] cells = rows.get(993);
        assertArrayEquals(new String[] {"setBlob(InputStream)", "*", "*",
                "!PSQLException|25P01", "setter"}, cells);

        List<Integer> witnesses = new ArrayList<>();
        for (int i = 0; i < rows.size(); i++) {
            if (rows.get(i)[0].equals("setBlob(InputStream)")) {
                witnesses.add(i);
            }
        }
        assertEquals(List.of(993), witnesses);
        assertEquals("*", cells[1]);
        assertEquals("*", cells[2]);
        Matcher outcome = ERROR.matcher(cells[3]);
        assertTrue(outcome.matches(), cells[3]);
        assertEquals("PSQLException", outcome.group(1));
        assertEquals("25P01", outcome.group(2));
        assertEquals("setter", cells[4]);
        LobRow witness = new LobRow(993, cells[0], outcome.group(1), outcome.group(2));

        Allocation all = allocate(rows, Set.of());
        Allocation remaining = allocate(rows, Set.of(witness.index()));
        Set<Execution> runtimeExecutions = new HashSet<>();
        for (Pair pair : PAIRS) {
            runtimeExecutions.add(new Execution(witness.index(), witness.id(),
                    pair.zone(), pair.stringType()));
        }
        Allocation runtime = new Allocation(Set.of(witness.index()), Set.of(witness.id()),
                runtimeExecutions);
        // JDBC-TYPES 8.9: A 4088/3299/12922 (3299, 3299, 3299, 3025); A-R 4087/3298/12918
        // (3298, 3298, 3298, 3024); R 1/1/4 (1, 1, 1, 1). SET-05 owns the fixture.
        assertAllocation(all, 4088, 3299, 12922, List.of(3299L, 3299L, 3299L, 3025L), "A");
        assertAllocation(remaining, 4087, 3298, 12918, List.of(3298L, 3298L, 3298L, 3024L),
                "A-R");
        assertAllocation(runtime, 1, 1, 4, List.of(1L, 1L, 1L, 1L), "R");
        Set<Integer> unionRows = new HashSet<>(remaining.rows());
        unionRows.add(witness.index());
        assertEquals(all.rows(), unionRows, "A = (A-R) union R rows");
        Set<String> unionIds = new HashSet<>(remaining.ids());
        unionIds.addAll(runtime.ids());
        assertEquals(all.ids(), unionIds, "A = (A-R) union R case ids");
        Set<Execution> unionExecutions = new HashSet<>(remaining.executions());
        unionExecutions.addAll(runtime.executions());
        assertEquals(all.executions(), unionExecutions, "A = (A-R) union R executions");

        try (Connection setup = db.connect()) {
            ddl(setup, "CREATE TABLE lob_autocommit (data oid)");
        }
        Set<Execution> invocations = new HashSet<>();
        for (String zone : List.of("UTC", "Europe/Warsaw")) {
            TimeZone saved = TimeZone.getDefault();
            TimeZone.setDefault(TimeZone.getTimeZone(zone));
            try {
                for (String stringType : List.of("default", "unspecified")) {
                    Properties props = new Properties();
                    if (stringType.equals("unspecified")) {
                        props.setProperty("stringtype", "unspecified");
                    }
                    try (Connection conn = db.connect(props)) {
                        conn.setAutoCommit(true);
                        try (PreparedStatement ps = conn.prepareStatement(
                                "INSERT INTO lob_autocommit (data) VALUES (?)")) {
                            SQLException error = assertPsqlState(witness.state(),
                                    () -> ps.setBlob(1, stream("abc")));
                            assertEquals(witness.type(), error.getClass().getSimpleName());
                            assertEquals(witness.state(), error.getSQLState());
                        }
                        try (Statement stmt = conn.createStatement();
                                ResultSet count = stmt.executeQuery(
                                        "SELECT count(*) FROM lob_autocommit")) {
                            assertTrue(count.next());
                            assertEquals(0L, count.getLong(1));
                        }
                    }
                    assertTrue(invocations.add(new Execution(witness.index(), witness.id(),
                            zone, stringType)), "duplicate invocation " + zone + "/" + stringType);
                }
            } finally {
                TimeZone.setDefault(saved);
            }
        }
        assertEquals(Set.of(
                new Execution(993, witness.id(), "UTC", "default"),
                new Execution(993, witness.id(), "UTC", "unspecified"),
                new Execution(993, witness.id(), "Europe/Warsaw", "default"),
                new Execution(993, witness.id(), "Europe/Warsaw", "unspecified")), invocations);
    }

    @Test
    void labels(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            conn.setAutoCommit(false);
            ddl(conn, "CREATE TABLE lob_label (data oid)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO lob_label (data) VALUES (?)")) {
                ps.setBlob(1, stream("abc"));
                assertEquals(1, ps.executeUpdate());
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery("SELECT data FROM lob_label")) {
                assertTrue(rows.next());
                Blob blob = rows.getBlob("data");
                assertNotNull(blob);
                assertArrayEquals(ABC, blob.getBytes(1, 10));
                Clob clob = rows.getClob("data");
                assertNotNull(clob);
                assertEquals("abc", clob.getSubString(1, 3));
                assertFalse(rows.wasNull());
            }
        }
    }

    private static Allocation allocate(List<String[]> rows, Set<Integer> skipped) {
        Set<Integer> indexes = new HashSet<>();
        Set<String> ids = new HashSet<>();
        Set<Execution> executions = new HashSet<>();
        for (int i = 0; i < rows.size(); i++) {
            if (skipped.contains(i)) {
                continue;
            }
            String[] cells = rows.get(i);
            assertEquals(5, cells.length, "row " + i);
            String stringType = cells[1];
            String zone = cells[2];
            assertTrue(STRING_TYPES.contains(stringType), "stringtype " + stringType);
            assertTrue(ZONES.contains(zone), "jvm " + zone);
            assertTrue(indexes.add(i), "duplicate row " + i);
            ids.add(cells[0]);
            int applicable = 0;
            for (Pair pair : PAIRS) {
                if (applies(stringType, zone, pair)) {
                    applicable++;
                    assertTrue(executions.add(new Execution(i, cells[0], pair.zone(),
                            pair.stringType())), "duplicate execution at " + i);
                }
            }
            assertTrue(applicable > 0, "zero-applicability row " + i);
        }
        return new Allocation(indexes, ids, executions);
    }

    private static boolean applies(String stringType, String zone, Pair pair) {
        return (stringType.equals("*") || stringType.equals(pair.stringType()))
                && (zone.equals("*") || zone.equals(pair.zone()))
                && !(pair.stringType().equals("unspecified") && !zone.equals("*")
                        && !pair.zone().equals("UTC"));
    }

    private static void assertAllocation(Allocation allocation, int rows, int ids, int executions,
            List<Long> pairCounts, String name) {
        assertEquals(rows, allocation.rows().size(), name + " rows");
        assertEquals(ids, allocation.ids().size(), name + " case ids");
        assertEquals(executions, allocation.executions().size(), name + " executions");
        List<Long> actual = new ArrayList<>();
        for (Pair pair : PAIRS) {
            long count = 0L;
            for (Execution execution : allocation.executions()) {
                if (execution.zone().equals(pair.zone())
                        && execution.stringType().equals(pair.stringType())) {
                    count++;
                }
            }
            actual.add(count);
        }
        assertEquals(pairCounts, actual, name + " ordered per-combination executions");
    }

    private static void ddl(Connection conn, String sql) throws SQLException {
        try (Statement stmt = conn.createStatement()) {
            stmt.executeUpdate(sql);
        }
    }

    private static long longValue(Connection conn, String sql, String column) throws SQLException {
        try (Statement stmt = conn.createStatement(); ResultSet rows = stmt.executeQuery(sql)) {
            assertTrue(rows.next(), sql);
            return rows.getLong(column);
        }
    }

    private static byte[] blobBytes(Connection conn, String sql, long length) throws SQLException {
        try (Statement stmt = conn.createStatement(); ResultSet rows = stmt.executeQuery(sql)) {
            assertTrue(rows.next(), sql);
            Blob blob = rows.getBlob(1);
            assertNotNull(blob, sql);
            assertEquals(length, blob.length(), sql);
            return blob.getBytes(1, 10);
        }
    }

    private static InputStream stream(String text) {
        return new ByteArrayInputStream(utf8(text));
    }

    private static byte[] utf8(String text) {
        return text.getBytes(StandardCharsets.UTF_8);
    }

    private static SQLException assertPsqlState(String state, Executable call) {
        SQLException error = assertSqlState(state, call);
        assertEquals("PSQLException", error.getClass().getSimpleName());
        return error;
    }
}