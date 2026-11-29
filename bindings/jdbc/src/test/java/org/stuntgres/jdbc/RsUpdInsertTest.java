package org.stuntgres.jdbc;

import static java.sql.ResultSet.CONCUR_UPDATABLE;
import static java.sql.ResultSet.TYPE_FORWARD_ONLY;
import static java.sql.ResultSet.TYPE_SCROLL_INSENSITIVE;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** The insert row of an updatable result set: insertRow and the row it appends. */
@DatabaseTest
@ReferenceToo
class RsUpdInsertTest {
    @Test
    void insertRow(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            fixture(stmt, "upd_insert_row",
                    "id integer PRIMARY KEY, v integer, s text DEFAULT 'd'", "(1, 10, 'a')");
            try (Statement upd = updatable(connection, TYPE_SCROLL_INSENSITIVE);
                    ResultSet rs = upd.executeQuery("SELECT id, v, s, v * 2 AS twice "
                            + "FROM upd_insert_row ORDER BY id")) {
                rs.moveToInsertRow();
                // as pgjdbc shows (PgResultSet.getRow): 0 on the insert row.
                assertEquals(0, rs.getRow());
                rs.updateInt(1, 2);
                rs.updateInt(2, 20);
                rs.insertRow();
                // The cursor stays on the insert row (F 4.3; PgResultSet.insertRow).
                assertEquals(0, rs.getRow());
                // The server fills the default, so the table holds it (F 4.3, decision 7).
                assertEquals(List.of(List.of("1", "10", "a"), List.of("2", "20", "d")),
                        rows(connection, "SELECT id, v, s FROM upd_insert_row ORDER BY id"));
                rs.moveToCurrentRow();
                assertTrue(rs.last());
                assertEquals(2, rs.getRow());
                assertEquals(2, rs.getInt(1));
                assertEquals(20, rs.getInt(2));
                // F 4.3 decision 7: the appended row is the stored row ('d'); pgjdbc
                // builds it from the client values, so reference mode shows null.
                assertEquals(db.mode() == Mode.REFERENCE ? null : "d", rs.getString(3));
                // An expression column has no stored value and stays SQL NULL.
                assertNull(rs.getObject(4));
                assertTrue(rs.wasNull());
            }
        }
    }

    @Test
    void notOnInsertRow(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            fixture(stmt, "upd_insert_not_on_row", "id integer PRIMARY KEY, v integer",
                    "(1, 10), (2, 20)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rs = upd.executeQuery(
                            "SELECT id, v FROM upd_insert_not_on_row ORDER BY id")) {
                // as pgjdbc shows (PgResultSet.insertRow): 24000 before the first row,
                assertState("24000", rs::insertRow);
                assertTrue(rs.next());
                // ... on a current row,
                assertState("24000", rs::insertRow);
                while (rs.next()) {
                    // Consume the remaining row; the cursor ends after the last row.
                }
                assertEquals(0, rs.getRow());
                // ... and after the last row.
                assertState("24000", rs::insertRow);
            }
            assertEquals("2", count(connection, "upd_insert_not_on_row"));
        }
    }

    @Test
    void noValues(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            create(stmt, "upd_insert_no_values",
                    "id integer PRIMARY KEY, v integer DEFAULT 7");
            try (Statement upd = updatable(connection, TYPE_SCROLL_INSENSITIVE);
                    ResultSet rs = upd.executeQuery("SELECT id, v FROM upd_insert_no_values")) {
                rs.moveToInsertRow();
                // pgjdbc 42.7.13 throws INVALID_PARAMETER_VALUE (PgResultSet.insertRow),
                // not the design's 24000; the record allows what pgjdbc shows.
                assertState("22023", rs::insertRow);
                // The failed call leaves the insert row and its pending values intact.
                assertEquals(0, rs.getRow());
                rs.updateInt(1, 1);
                rs.insertRow();
                rs.moveToCurrentRow();
                assertTrue(rs.last());
                assertEquals(1, rs.getRow());
                assertEquals(1, rs.getInt(1));
            }
            assertEquals(List.of(List.of("1", "7")),
                    rows(connection, "SELECT id, v FROM upd_insert_no_values"));
        }
    }

    @Test
    void twice(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            create(stmt, "upd_insert_twice",
                    "id integer PRIMARY KEY, v integer DEFAULT 7, s text DEFAULT 'd'");
            try (Statement upd = updatable(connection, TYPE_SCROLL_INSENSITIVE);
                    ResultSet rs = upd.executeQuery(
                            "SELECT id, v, s FROM upd_insert_twice ORDER BY id")) {
                rs.moveToInsertRow();
                rs.updateInt(1, 1);
                rs.updateInt(2, 10);
                rs.updateString(3, "a");
                rs.insertRow();
                assertEquals(0, rs.getRow());
                rs.updateInt(1, 2);
                rs.insertRow();
                // Pending values were cleared: the second INSERT names id only, so the
                // table takes both defaults (PgResultSet.clearRowBuffer).
                assertEquals(List.of(List.of("1", "10", "a"), List.of("2", "7", "d")),
                        rows(connection, "SELECT id, v, s FROM upd_insert_twice ORDER BY id"));
                rs.moveToCurrentRow();
                assertTrue(rs.last());
                assertEquals(2, rs.getRow());
                assertEquals(2, rs.getInt(1));
                assertTrue(rs.first());
                assertEquals(1, rs.getRow());
                assertEquals(1, rs.getInt(1));
            }
        }
    }

    @Test
    void serialKey(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            create(stmt, "upd_insert_serial", "id serial PRIMARY KEY, v integer");
            try (Statement upd = updatable(connection, TYPE_SCROLL_INSENSITIVE);
                    ResultSet rs = upd.executeQuery(
                            "SELECT id, v FROM upd_insert_serial ORDER BY id")) {
                rs.moveToInsertRow();
                rs.updateInt(2, 10);
                rs.insertRow();
                rs.moveToCurrentRow();
                assertTrue(rs.last());
                // pgjdbc fills key columns from the generated keys; the server fills ours.
                assertEquals(1, rs.getRow());
                assertEquals(1, rs.getInt(1));
                assertEquals(10, rs.getInt(2));
            }
            assertEquals(List.of(List.of("1", "10")),
                    rows(connection, "SELECT id, v FROM upd_insert_serial"));
        }
    }

    @Test
    void emptyResult(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            create(stmt, "upd_insert_empty", "id integer PRIMARY KEY, v integer DEFAULT 7");
            try (Statement upd = updatable(connection, TYPE_SCROLL_INSENSITIVE);
                    ResultSet rs = upd.executeQuery("SELECT id, v FROM upd_insert_empty")) {
                // No next() here: it would move this driver's cursor off -1 even on an
                // empty result, and the before-first expectation belongs to the insert.
                assertFalse(rs.isBeforeFirst());
                rs.moveToInsertRow();
                rs.updateInt(1, 1);
                rs.insertRow();
                // On the insert row every position predicate is false (PgResultSet).
                assertEquals(0, rs.getRow());
                assertFalse(rs.isBeforeFirst());
                assertFalse(rs.isAfterLast());
                assertFalse(rs.isFirst());
                assertFalse(rs.isLast());
                rs.moveToCurrentRow();
                // The appended row makes one row: before it, then on it.
                assertTrue(rs.isBeforeFirst());
                assertEquals(0, rs.getRow());
                assertTrue(rs.next());
                assertEquals(1, rs.getRow());
                assertEquals(1, rs.getInt(1));
                assertTrue(rs.isFirst());
                assertTrue(rs.isLast());
                assertFalse(rs.next());
                assertTrue(rs.isAfterLast());
            }
            assertEquals(List.of(List.of("1", "7")),
                    rows(connection, "SELECT id, v FROM upd_insert_empty"));
        }
    }

    @Test
    void updateArrayAndSqlXml(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            create(stmt, "upd_insert_array", "id integer PRIMARY KEY, a int4[]");
            try (Statement upd = updatable(connection, TYPE_SCROLL_INSENSITIVE);
                    ResultSet rs = upd.executeQuery("SELECT id, a FROM upd_insert_array")) {
                rs.moveToInsertRow();
                rs.updateInt(1, 1);
                rs.updateArray(2, connection.createArrayOf("int4", new Integer[] {1, 2, 3}));
                rs.insertRow();
                rs.moveToCurrentRow();
                assertTrue(rs.last());
                // Decision 7: the appended row is the server's array text here
                // ({1,2,3}); pgjdbc builds it from the client PgArray, whose text
                // quotes every element (PgResultSet.setRowBufferColumn -> String.valueOf,
                // ArrayEncoding.NumberArrayEncoder.appendArray).
                assertEquals(db.mode() == Mode.REFERENCE ? "{\"1\",\"2\",\"3\"}" : "{1,2,3}",
                        rs.getString(2));
                // The elements are the same in both drivers.
                assertArrayEquals(new Integer[] {1, 2, 3},
                        (Integer[]) rs.getArray(2).getArray());
            }
            assertEquals(List.of(List.of("1", "{1,2,3}")),
                    rows(connection, "SELECT id, a::text FROM upd_insert_array"));
        }
    }

    @Test
    void serverError(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            fixture(stmt, "upd_insert_conflict", "id integer PRIMARY KEY, v integer",
                    "(1, 10), (2, 20)");
            try (Statement upd = updatable(connection, TYPE_SCROLL_INSENSITIVE);
                    ResultSet rs = upd.executeQuery(
                            "SELECT id, v FROM upd_insert_conflict ORDER BY id")) {
                rs.moveToInsertRow();
                rs.updateInt(1, 1);
                rs.updateInt(2, 99);
                // as pgjdbc shows (PgResultSet.insertRow): the server's 23505 is passed on.
                assertState("23505", rs::insertRow);
                // Insert row, pending values and result rows survive (F 4.4).
                assertEquals(0, rs.getRow());
                assertEquals("2", count(connection, "upd_insert_conflict"));
                assertState("23505", rs::insertRow);
                rs.updateInt(1, 3);
                rs.insertRow();
                rs.moveToCurrentRow();
                assertTrue(rs.last());
                assertEquals(3, rs.getRow());
                assertEquals(3, rs.getInt(1));
                assertEquals(99, rs.getInt(2));
                assertEquals("42", queryString(connection, "SELECT 42"));
            }
            assertEquals(
                    List.of(List.of("1", "10"), List.of("2", "20"), List.of("3", "99")),
                    rows(connection, "SELECT id, v FROM upd_insert_conflict ORDER BY id"));
        }
    }

    private static Statement updatable(Connection connection, int type) throws SQLException {
        return connection.createStatement(type, CONCUR_UPDATABLE);
    }
    private static void assertState(String state, Executable call) {
        // The two drivers have the same exception type name in different packages.
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
    private static void create(Statement stmt, String name, String definition)
            throws SQLException {
        stmt.executeUpdate("CREATE TABLE " + name + " (" + definition + ")");
    }
    private static void fixture(Statement stmt, String name, String definition, String values)
            throws SQLException {
        create(stmt, name, definition);
        stmt.executeUpdate("INSERT INTO " + name + " VALUES " + values);
    }
    private static String count(Connection connection, String table) throws SQLException {
        return queryString(connection, "SELECT count(*) FROM " + table);
    }
}