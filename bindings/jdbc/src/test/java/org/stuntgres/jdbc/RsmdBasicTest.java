package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrowsExactly;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.sql.Types;
import java.util.ArrayList;
import java.util.List;
import java.util.StringJoiner;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.core.TestData;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class RsmdBasicTest {
    private static final String EXPRESSIONS = "SELECT 1 AS n, 'x'::varchar(5) AS \"Label\"";
    private static final String RESOURCE = "types-rsmd.tsv";

    @Test
    void expression(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement();
                var rows = statement.executeQuery(EXPRESSIONS)) {
            ResultSetMetaData meta = rows.getMetaData();
            assertEquals(2, meta.getColumnCount());
            assertColumn(meta, 1, "n", Types.INTEGER, "int4", "java.lang.Integer", 10, 0, 11,
                    true, false);
            assertColumn(meta, 2, "Label", Types.VARCHAR, "varchar", "java.lang.String",
                    5, 0, 5, false, true);
        }
    }

    @Test
    void constants(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement();
                var rows = statement.executeQuery(EXPRESSIONS)) {
            ResultSetMetaData meta = rows.getMetaData();
            assertConstants(meta, 1);
            assertConstants(meta, 2);
        }
    }

    @Test
    void currency(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement();
                var rows = statement.executeQuery(
                        "SELECT NULL::money, NULL::money[], NULL::numeric, NULL::text")) {
            ResultSetMetaData meta = rows.getMetaData();
            assertTrue(meta.isCurrency(1));
            assertFalse(meta.isCurrency(2));
            assertFalse(meta.isCurrency(3));
            assertFalse(meta.isCurrency(4));
        }
    }

    @Test
    void numericModifier(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement();
                var rows = statement.executeQuery(
                        "SELECT 1::numeric(10,2) AS sized, 1::numeric AS unsized")) {
            ResultSetMetaData meta = rows.getMetaData();
            assertColumn(meta, 1, "sized", Types.NUMERIC, "numeric", "java.math.BigDecimal",
                    10, 2, 12, true, false);
            assertColumn(meta, 2, "unsized", Types.NUMERIC, "numeric", "java.math.BigDecimal",
                    0, 0, 131089, true, false);
        }
    }

    @Test
    void recordedTypes(TestDatabase db) throws SQLException {
        List<String[]> columns = TestData.rows(RESOURCE).stream()
                .filter(row -> !row[1].equals("-")).toList();
        assertEquals(151, columns.size());
        StringJoiner definitions = new StringJoiner(", ", "CREATE TABLE rsmd_basic (", ")");
        for (int i = 0; i < columns.size(); i++) {
            definitions.add("c" + (i + 1) + " " + TestData.unescape(columns.get(i)[0]));
        }
        try (var connection = db.connect(); var statement = connection.createStatement()) {
            statement.executeUpdate("CREATE EXTENSION hstore");
            statement.executeUpdate("CREATE TYPE mood AS ENUM ('ok')");
            statement.executeUpdate("CREATE DOMAIN posint AS int4 CHECK (VALUE > 0)");
            statement.executeUpdate("CREATE DOMAIN shortname AS varchar(10) NOT NULL");
            statement.executeUpdate("CREATE TYPE pair AS (number int4, word text)");
            statement.executeUpdate("CREATE TYPE \"Mixed Case\" AS ENUM ('ok')");
            statement.executeUpdate("CREATE SCHEMA s2");
            statement.executeUpdate("CREATE TYPE s2.color AS ENUM ('blue')");
            statement.executeUpdate("CREATE TYPE s2.\"Odd.Name\" AS (number int4)");
            statement.executeUpdate(definitions.toString());
            if (db.mode() == Mode.REFERENCE) {
                // Reproduce the reference recording's array-element lookups before sampling.
                warmReferenceArrayElement(connection, "interval");
                warmReferenceArrayElement(connection, "\"public\".\"Mixed Case\"");
            }
            try (var rows = statement.executeQuery("SELECT * FROM rsmd_basic")) {
                assertFalse(rows.next());
                ResultSetMetaData meta = rows.getMetaData();
                assertEquals(columns.size(), meta.getColumnCount());
                List<Executable> checks = new ArrayList<>(columns.size());
                for (int i = 0; i < columns.size(); i++) {
                    int index = i + 1;
                    String[] expected = columns.get(i);
                    checks.add(() -> checkRecorded(db.mode(), meta, index, expected));
                }
                assertAll("recorded columns", checks);
            }
        }
    }

    @Test
    void badIndex(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement();
                var rows = statement.executeQuery(EXPRESSIONS)) {
            ResultSetMetaData meta = rows.getMetaData();
            for (int index : new int[] {0, 3}) {
                SQLException failure = assertSqlState("22023", () -> meta.getColumnType(index));
                assertEquals("PSQLException", failure.getClass().getSimpleName());
                if (db.mode() != Mode.REFERENCE) {
                    assertEquals("The column index is out of range: " + index
                            + ", number of columns: 2.", failure.getMessage());
                }
            }
        }
    }

    @Test
    void wrapper(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement();
                var rows = statement.executeQuery(EXPRESSIONS)) {
            ResultSetMetaData meta = rows.getMetaData();
            assertTrue(meta.isWrapperFor(ResultSetMetaData.class));
            assertSame(meta, meta.unwrap(ResultSetMetaData.class));
            assertFalse(meta.isWrapperFor(Connection.class));
            SQLException failure = assertThrowsExactly(SQLException.class,
                    () -> meta.unwrap(Connection.class));
            assertNull(failure.getSQLState());
        }
    }

    @Test
    void retainedAfterClose(TestDatabase db) throws SQLException {
        ResultSetMetaData meta;
        try (var connection = db.connect(); var statement = connection.createStatement();
                var rows = statement.executeQuery(EXPRESSIONS)) {
            meta = rows.getMetaData();
        }
        assertEquals(2, meta.getColumnCount());
        assertColumn(meta, 2, "Label", Types.VARCHAR, "varchar", "java.lang.String",
                5, 0, 5, false, true);
        assertSame(meta, meta.unwrap(ResultSetMetaData.class));
    }

    private static void warmReferenceArrayElement(Connection connection, String typeName)
            throws SQLException {
        var array = connection.createArrayOf(typeName, new Object[0]);
        try {
            assertEquals(typeName, array.getBaseTypeName());
        } finally {
            array.free();
        }
    }

    private static void checkRecorded(Mode mode, ResultSetMetaData meta, int index, String[] row)
            throws SQLException {
        String className = row[6];
        if (mode == Mode.REFERENCE && className.startsWith("org.stuntgres.")) {
            className = "org.postgresql." + className.substring("org.stuntgres.".length());
        }
        String expectedClassName = className;
        // The four serial/identity names belong to the catalog metadata owner.
        String typeName = Boolean.parseBoolean(row[15]) ? null : row[5];
        assertAll("column " + index + " (" + row[0] + ")",
                () -> assertColumn(meta, index, "c" + index, Integer.parseInt(row[4]),
                        typeName, expectedClassName, Integer.parseInt(row[7]),
                        Integer.parseInt(row[8]), Integer.parseInt(row[9]),
                        Boolean.parseBoolean(row[10]), Boolean.parseBoolean(row[11])),
                () -> assertEquals(Boolean.parseBoolean(row[12]), meta.isCurrency(index),
                        "currency"),
                () -> assertEquals(Boolean.parseBoolean(row[13]), meta.isSearchable(index),
                        "searchable"),
                () -> assertEquals(Boolean.parseBoolean(row[16]), meta.isReadOnly(index),
                        "read-only"),
                () -> assertEquals(Boolean.parseBoolean(row[17]), meta.isWritable(index),
                        "writable"),
                () -> assertEquals(Boolean.parseBoolean(row[18]), meta.isDefinitelyWritable(index),
                        "definitely writable"),
                () -> assertEquals("", meta.getCatalogName(index), "catalog"),
                () -> assertEquals("", meta.getSchemaName(index), "schema"));
    }

    private static void assertColumn(ResultSetMetaData meta, int index, String label, int jdbcType,
            String typeName, String className, int precision, int scale, int displaySize,
            boolean signed, boolean caseSensitive) throws SQLException {
        assertAll("column " + index + " (" + label + ")",
                () -> assertEquals(label, meta.getColumnLabel(index), "label"),
                () -> assertEquals(label, meta.getColumnName(index), "name"),
                () -> assertEquals(jdbcType, meta.getColumnType(index), "JDBC type"),
                () -> {
                    if (typeName != null) {
                        assertEquals(typeName, meta.getColumnTypeName(index), "type name");
                    }
                },
                () -> assertEquals(className, meta.getColumnClassName(index), "class name"),
                () -> assertEquals(precision, meta.getPrecision(index), "precision"),
                () -> assertEquals(scale, meta.getScale(index), "scale"),
                () -> assertEquals(displaySize, meta.getColumnDisplaySize(index), "display size"),
                () -> assertEquals(signed, meta.isSigned(index), "signed"),
                () -> assertEquals(caseSensitive, meta.isCaseSensitive(index), "case-sensitive"));
    }

    private static void assertConstants(ResultSetMetaData meta, int index) throws SQLException {
        assertTrue(meta.isSearchable(index));
        assertFalse(meta.isReadOnly(index));
        assertTrue(meta.isWritable(index));
        assertFalse(meta.isDefinitelyWritable(index));
        assertEquals("", meta.getCatalogName(index));
        assertEquals("", meta.getSchemaName(index));
    }
}
