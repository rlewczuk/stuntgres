package org.stuntgres.jdbc;

import static java.sql.ResultSet.CONCUR_UPDATABLE;
import static java.sql.ResultSet.TYPE_FORWARD_ONLY;
import static java.sql.ResultSet.TYPE_SCROLL_INSENSITIVE;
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
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** The row operations of an updatable result set and their effect on the rows. */
@DatabaseTest
@ReferenceToo
class RsUpdRowsTest {
    @Test
    void updateRow(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Connection other = db.connect();
                Statement stmt = connection.createStatement();
                Statement change = other.createStatement()) {
            fixture(stmt, "upd_rows_update", "id integer PRIMARY KEY, v integer, s text",
                    "(1, 10, 'a'), (2, 20, 'b')");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rs = upd.executeQuery("SELECT id, v, s, v * 2 AS twice "
                            + "FROM upd_rows_update ORDER BY id")) {
                assertTrue(rs.next());
                rs.updateInt(2, 11);
                rs.updateString(3, "aa");
                rs.updateRow();
                // as pgjdbc shows (PgResultSet.updateRow/getTableName): reference-first.
                assertEquals(11, rs.getInt(2));
                assertEquals("aa", rs.getString(3));
                assertEquals(1, rs.getInt(1));
                assertEquals(1, rs.getRow());
                assertEquals(20, rs.getInt(4));
                assertEquals("v", rs.getMetaData().getColumnName(2));
                assertEquals(List.of(List.of("11", "aa", "22")),
                        rows(connection, "SELECT v, s, v * 2 FROM upd_rows_update WHERE id = 1"));
                assertEquals("upd_rows_update", rs.getMetaData().getTableName(2));
                // as pgjdbc shows (PgResultSet.updateRow): no SQL once cleared, then v only.
                change.executeUpdate("UPDATE upd_rows_update SET v = 99, s = 'zz' WHERE id = 1");
                rs.updateRow();
                assertEquals(11, rs.getInt(2));
                rs.updateInt(2, 50);
                rs.updateRow();
            }
            assertEquals(List.of(List.of("50", "zz")),
                    rows(connection, "SELECT v, s FROM upd_rows_update WHERE id = 1"));
        }
    }

    @Test
    void updateNull(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            fixture(stmt, "upd_rows_null", "id integer PRIMARY KEY, v integer", "(1, 10)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rs = upd.executeQuery("SELECT id, v FROM upd_rows_null")) {
                assertTrue(rs.next());
                rs.updateNull(2);
                rs.updateRow();
                // as pgjdbc shows (PgResultSet.updateNull): SQL NULL in the row.
                assertNull(rs.getObject(2));
                assertTrue(rs.wasNull());
                assertEquals(1, rs.getRow());
            }
            assertNull(queryString(connection, "SELECT v FROM upd_rows_null WHERE id = 1"));
        }
    }

    @Test
    void updateRowWithoutChanges(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            fixture(stmt, "upd_rows_nochange", "id integer PRIMARY KEY, v integer", "(1, 10)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rs = upd.executeQuery("SELECT id, v FROM upd_rows_nochange")) {
                assertTrue(rs.next());
                // as pgjdbc shows (PgResultSet.updateRow): no SQL when nothing is pending.
                rs.updateRow();
                assertEquals(1, rs.getRow());
                assertEquals(10, rs.getInt(2));
            }
            assertEquals("10", queryString(connection,
                    "SELECT v FROM upd_rows_nochange WHERE id = 1"));
        }
    }

    @Test
    void updateRowOnInsertRow(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            fixture(stmt, "upd_rows_insert", "id integer PRIMARY KEY, v integer", "(1, 10)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rs = upd.executeQuery("SELECT id, v FROM upd_rows_insert")) {
                assertTrue(rs.next());
                rs.moveToInsertRow();
                rs.updateInt(1, 2);
                // as pgjdbc shows (PgResultSet.updateRow): 24000 on the insert row.
                assertState("24000", rs::updateRow);
            }
            assertEquals("1", queryString(connection,
                    "SELECT count(*) FROM upd_rows_insert WHERE id = 1"));
            fixture(stmt, "upd_rows_insert_pending",
                    "id integer PRIMARY KEY, v integer", "(1, 10), (2, 20)");
            try (Statement upd = updatable(connection, TYPE_SCROLL_INSENSITIVE);
                    ResultSet rs = upd.executeQuery(
                            "SELECT id, v FROM upd_rows_insert_pending ORDER BY id")) {
                assertTrue(rs.next());
                rs.moveToInsertRow();
                rs.updateInt(1, 99);
                // as pgjdbc shows (PgResultSet.last/updateRow): pending survives, the key applies.
                assertTrue(rs.last());
                rs.updateRow();
                assertEquals(2, rs.getRow());
                assertEquals(2, rs.getInt(1));
                rs.updateInt(2, 66);
                rs.updateRow();
            }
            assertEquals(List.of(List.of("1", "10"), List.of("99", "66")),
                    rows(connection, "SELECT id, v FROM upd_rows_insert_pending ORDER BY id"));
        }
    }

    @Test
    void deleteRow(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            // as pgjdbc shows (PgResultSet.deleteRow): position, flags, current and next.
            deleteCase(connection, stmt, "upd_rows_delete_first", 3, 1, 0,
                    true, false, false, false, -1, 2);
            deleteCase(connection, stmt, "upd_rows_delete_middle", 3, 2, 1,
                    false, true, false, false, -1, 3);
            deleteCase(connection, stmt, "upd_rows_delete_last", 3, 0, 2,
                    false, false, true, false, 2, -1);
            deleteCase(connection, stmt, "upd_rows_delete_only", 1, 1, 0,
                    false, false, false, false, -1, -1);
        }
    }

    @Test
    void deleteRowOnInsertRow(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            fixture(stmt, "upd_rows_delete_insert", "id integer PRIMARY KEY", "(1)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rs = upd.executeQuery("SELECT id FROM upd_rows_delete_insert")) {
                assertTrue(rs.next());
                rs.moveToInsertRow();
                // as pgjdbc shows (PgResultSet.deleteRow): 24000 on the insert row.
                assertState("24000", rs::deleteRow);
            }
            assertEquals("1", count(connection, "upd_rows_delete_insert"));
        }
    }

    @Test
    void deleteRowNotOnRow(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            fixture(stmt, "upd_rows_delete_off", "id integer PRIMARY KEY", "(1), (2)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rs = upd.executeQuery(
                            "SELECT id FROM upd_rows_delete_off ORDER BY id")) {
                // as pgjdbc shows (PgResultSet.deleteRow): 24000 before and after the rows.
                assertState("24000", rs::deleteRow);
                while (rs.next()) { } // Consume every row to reach the after-last position.
                assertEquals(0, rs.getRow());
                assertState("24000", rs::deleteRow);
            }
            assertEquals("2", count(connection, "upd_rows_delete_off"));
        }
    }

    @Test
    void refreshRow(TestDatabase db) throws SQLException {
        try (Connection first = db.connect(); Connection second = db.connect();
                Statement stmt = first.createStatement()) {
            fixture(stmt, "upd_rows_refresh", "id integer PRIMARY KEY, v integer",
                    "(1, 10), (2, 20)");
            try (Statement upd = updatable(first, TYPE_SCROLL_INSENSITIVE);
                    ResultSet rs = upd.executeQuery(
                            "SELECT id, v FROM upd_rows_refresh ORDER BY id")) {
                // as pgjdbc shows (PgResultSet.refreshRow): silent off a row.
                rs.beforeFirst();
                rs.refreshRow();
                assertTrue(rs.isBeforeFirst());
                assertEquals(0, rs.getRow());
                assertTrue(rs.next());
                assertEquals(10, rs.getInt(2));
                try (Statement change = second.createStatement()) {
                    change.executeUpdate("UPDATE upd_rows_refresh SET v = 99 WHERE id = 1");
                }
                assertEquals(10, rs.getInt(2));
                rs.refreshRow();
                // as pgjdbc shows (PgResultSet.refreshRow): the fetched row replaces it.
                assertEquals(99, rs.getInt(2));
                assertEquals(1, rs.getRow());
                // as pgjdbc shows (PgResultSet.refreshRow): pending kept; reference-first.
                rs.updateInt(2, 5);
                rs.refreshRow();
                assertEquals(99, rs.getInt(2));
                assertEquals(1, rs.getRow());
                rs.updateRow();
                assertEquals(5, rs.getInt(2));
                rs.moveToInsertRow();
                assertState("24000", rs::refreshRow);
            }
            assertEquals("5", queryString(first, "SELECT v FROM upd_rows_refresh WHERE id = 1"));
        }
    }

    @Test
    void keyUpdate(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            fixture(stmt, "upd_rows_key", "id integer PRIMARY KEY, v integer", "(1, 1), (2, 2)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rs = upd.executeQuery("SELECT id, v FROM upd_rows_key ORDER BY id")) {
                assertTrue(rs.next());
                rs.updateInt(1, 10);
                rs.updateRow();
                // as pgjdbc shows (PgResultSet.updateRow): the row holds the new key 10.
                assertEquals(10, rs.getInt(1));
                assertEquals(1, rs.getInt(2));
                assertEquals("1",
                        queryString(connection, "SELECT count(*) FROM upd_rows_key WHERE id = 10"));
                assertEquals("0",
                        queryString(connection, "SELECT count(*) FROM upd_rows_key WHERE id = 1"));
                rs.updateInt(2, 11);
                rs.updateRow();
                assertEquals(11, rs.getInt(2));
                assertEquals("11", queryString(connection,
                        "SELECT v FROM upd_rows_key WHERE id = 10"));
                assertEquals("2", count(connection, "upd_rows_key"));
            }
        }
    }

    @Test
    void serverError(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            fixture(stmt, "upd_rows_conflict", "id integer PRIMARY KEY, u integer, UNIQUE (u)",
                    "(1, 10), (2, 20)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rs = upd.executeQuery(
                            "SELECT id, u FROM upd_rows_conflict ORDER BY id")) {
                assertTrue(rs.next());
                rs.updateInt(2, 20);
                // as pgjdbc shows (PgResultSet.updateRow): 23505, old row, live link, pending.
                assertState("23505", rs::updateRow);
                assertEquals(10, rs.getInt(2));
                assertEquals(1, rs.getInt(1));
                assertEquals(1, rs.getRow());
                assertEquals("10", queryString(connection,
                        "SELECT u FROM upd_rows_conflict WHERE id = 1"));
                assertEquals("20", queryString(connection,
                        "SELECT u FROM upd_rows_conflict WHERE id = 2"));
                assertEquals("2", count(connection, "upd_rows_conflict"));
                assertEquals("42", queryString(connection, "SELECT 42"));
                assertState("23505", rs::updateRow);
            }
        }
    }

    @Test
    void rowFlags(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            fixture(stmt, "upd_rows_flags", "id integer PRIMARY KEY, v integer", "(1, 1), (2, 2)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rs = upd.executeQuery(
                            "SELECT id, v FROM upd_rows_flags ORDER BY id")) {
                // as pgjdbc shows (PgResultSet.rowUpdated/rowInserted/rowDeleted): false.
                assertFalseFlags(rs);
                assertTrue(rs.next());
                assertFalseFlags(rs);
                rs.updateInt(2, 5);
                assertFalseFlags(rs);
                rs.updateRow();
                assertFalseFlags(rs);
                rs.moveToInsertRow();
                assertFalseFlags(rs);
                rs.moveToCurrentRow();
                assertFalseFlags(rs);
                rs.deleteRow();
                assertFalseFlags(rs);
            }
        }
    }

    private static Statement updatable(Connection connection, int type) throws SQLException {
        return connection.createStatement(type, CONCUR_UPDATABLE);
    }
    private static void assertState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
    // Moves to the row (advances 0 means last()), deletes it and checks the outcome.
    private static void deleteCase(Connection connection, Statement stmt, String table,
            int inserted, int advances, int row, boolean before, boolean first, boolean last,
            boolean after, int currentId, int nextId) throws SQLException {
        fixture(stmt, table, "id integer PRIMARY KEY",
                inserted == 3 ? "(1), (2), (3)" : "(1)");
        try (Statement upd = updatable(connection, TYPE_SCROLL_INSENSITIVE);
                ResultSet rs = upd.executeQuery("SELECT id FROM " + table + " ORDER BY id")) {
            if (advances == 0) {
                assertTrue(rs.last());
            }
            for (int move = 0; move < advances; move++) {
                assertTrue(rs.next());
            }
            rs.deleteRow();
            assertEquals(row, rs.getRow());
            assertEquals(before, rs.isBeforeFirst());
            assertEquals(first, rs.isFirst());
            assertEquals(last, rs.isLast());
            assertEquals(after, rs.isAfterLast());
            if (currentId >= 0) {
                assertEquals(currentId, rs.getInt(1));
            }
            assertEquals(nextId >= 0, rs.next());
            if (nextId >= 0) {
                assertEquals(nextId, rs.getInt(1));
            }
        }
        assertEquals(inserted == 3 ? "2" : "0", count(connection, table));
    }
    private static void assertFalseFlags(ResultSet rs) throws SQLException {
        assertFalse(rs.rowUpdated());
        assertFalse(rs.rowInserted());
        assertFalse(rs.rowDeleted());
    }
    private static void fixture(Statement stmt, String name, String definition, String values)
            throws SQLException {
        stmt.executeUpdate("CREATE TABLE " + name + " (" + definition + ")");
        stmt.executeUpdate("INSERT INTO " + name + " VALUES " + values);
    }
    private static String count(Connection connection, String table) throws SQLException {
        return queryString(connection, "SELECT count(*) FROM " + table);
    }
}