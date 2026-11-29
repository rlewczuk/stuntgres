package org.stuntgres.jdbc;

import static java.nio.charset.StandardCharsets.US_ASCII;
import static java.sql.ResultSet.CONCUR_UPDATABLE;
import static java.sql.ResultSet.TYPE_FORWARD_ONLY;
import static java.sql.ResultSet.TYPE_SCROLL_INSENSITIVE;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;

import java.io.ByteArrayInputStream;
import java.io.StringReader;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** Pending values, the insert row and cancelRowUpdates of an updatable result set. */
@DatabaseTest
@ReferenceToo
class RsUpdValuesTest {
    @Test
    void notOnRow(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.executeUpdate(
                    "CREATE TABLE upd_values_not_on_row (id integer PRIMARY KEY, v integer)");
            stmt.executeUpdate("INSERT INTO upd_values_not_on_row VALUES (1, 1), (2, 2)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rows = upd.executeQuery(
                            "SELECT id, v FROM upd_values_not_on_row ORDER BY id")) {
                // No message text is asserted; the SQLState and class are pgjdbc's.
                assertInvalidCursor(() -> rows.updateInt(2, 5));
                assertTrue(rows.next());
                // The pgjdbc probe records 22023 for index 0 and 3 on a two-column row.
                assertInvalidColumn(() -> rows.updateInt(0, 5));
                assertInvalidColumn(() -> rows.updateInt(3, 5));
                while (rows.next()) {
                    // Consume the remaining row; the cursor ends after the last row.
                }
                assertEquals(0, rows.getRow());
                assertInvalidCursor(() -> rows.updateInt(2, 5));
            }
            stmt.executeUpdate("CREATE TABLE upd_values_not_on_row_empty "
                    + "(id integer PRIMARY KEY, v integer)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rows = upd.executeQuery(
                            "SELECT id, v FROM upd_values_not_on_row_empty")) {
                assertInvalidCursor(() -> rows.updateInt(2, 5));
                assertFalse(rows.next());
                assertInvalidCursor(() -> rows.updateInt(2, 5));
            }
        }
    }

    @Test
    void gettersSeeOldValue(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.executeUpdate(
                    "CREATE TABLE upd_values_getters_old (id integer PRIMARY KEY, v integer)");
            stmt.executeUpdate("INSERT INTO upd_values_getters_old VALUES (1, 1)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rows = upd.executeQuery(
                            "SELECT id, v FROM upd_values_getters_old")) {
                assertTrue(rows.next());
                rows.updateInt(2, 5);
                // The pgjdbc probe records getRow() 1 and getInt(2) 1 before updateRow;
                // getters are not overridden here and read the fetched row.
                assertEquals(1, rows.getRow());
                assertEquals(1, rows.getInt(2));
            }
        }
    }

    @Test
    void cancelRowUpdates(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.executeUpdate(
                    "CREATE TABLE upd_values_cancel (id integer PRIMARY KEY, v integer)");
            stmt.executeUpdate("INSERT INTO upd_values_cancel VALUES (1, 1)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rows = upd.executeQuery("SELECT id, v FROM upd_values_cancel")) {
                assertTrue(rows.next());
                rows.updateInt(2, 5);
                rows.cancelRowUpdates();
                assertEquals(1, rows.getInt(2));
                // updateRow is out of scope here; it only makes the discard observable.
                rows.updateRow();
                // The pgjdbc probe records the stored value 1 after this updateRow.
                assertEquals("1", queryString(connection,
                        "SELECT v FROM upd_values_cancel WHERE id = 1"));
                rows.moveToInsertRow();
                // The pgjdbc probe records 24000 for cancelRowUpdates on the insert row.
                assertInvalidCursor(rows::cancelRowUpdates);
            }
        }
    }

    @Test
    void insertRowState(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.executeUpdate("CREATE TABLE upd_values_insert_state "
                    + "(id integer PRIMARY KEY, v integer, s text)");
            stmt.executeUpdate("INSERT INTO upd_values_insert_state VALUES (1, 1, 'a')");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rows = upd.executeQuery(
                            "SELECT id, v, s FROM upd_values_insert_state")) {
                assertTrue(rows.next());
                assertEquals(1, rows.getRow());
                rows.moveToInsertRow();
                // The pgjdbc probe records getRow() 0 and four false predicates on the
                // insert row.
                assertEquals(0, rows.getRow());
                assertFalse(rows.isBeforeFirst());
                assertFalse(rows.isAfterLast());
                assertFalse(rows.isFirst());
                assertFalse(rows.isLast());
                // Getters on the insert row show the current row's fetched values.
                assertEquals(1, rows.getInt(2));
                assertEquals("a", rows.getString(3));
                rows.updateInt(2, 77);
                assertEquals(1, rows.getInt(2));
                // The pgjdbc probe records 24000 for next() while on the insert row.
                assertInvalidCursor(rows::next);
                rows.moveToCurrentRow();
                assertEquals(1, rows.getRow());
                assertTrue(rows.isFirst());
            }
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rows = upd.executeQuery(
                            "SELECT id, v, s FROM upd_values_insert_state")) {
                assertTrue(rows.isBeforeFirst());
                rows.moveToInsertRow();
                rows.moveToCurrentRow();
                // The pgjdbc probe records getRow() 0 and isBeforeFirst() true.
                assertEquals(0, rows.getRow());
                assertTrue(rows.isBeforeFirst());
            }
            // The second row makes absolute(2) and last() land on row 2. The insert-row
            // navigation outcomes below are recorded in the pgjdbc probe or follow the
            // pgjdbc source: refusals are 24000 and the others leave the insert row.
            stmt.executeUpdate("INSERT INTO upd_values_insert_state VALUES (2, 2, 'b')");
            try (Statement upd = updatable(connection, TYPE_SCROLL_INSENSITIVE);
                    ResultSet rows = upd.executeQuery(
                            "SELECT id, v FROM upd_values_insert_state ORDER BY id")) {
                assertTrue(rows.next());
                rows.moveToInsertRow();
                // The pgjdbc probe records 22023 for index 0 and 3 on the insert row of
                // a two-column result.
                assertInvalidColumn(() -> rows.updateInt(0, 5));
                assertInvalidColumn(() -> rows.updateInt(3, 5));
                assertInvalidCursor(rows::previous);
                assertInvalidCursor(() -> rows.relative(1));
                assertTrue(rows.absolute(2));
                assertEquals(2, rows.getRow());
                assertFalse(rows.isFirst());
                // Move back to the insert row so first() is tested leaving it.
                rows.moveToInsertRow();
                assertTrue(rows.first());
                assertEquals(1, rows.getRow());
                assertTrue(rows.isFirst());
                rows.moveToInsertRow();
                assertTrue(rows.last());
                assertEquals(2, rows.getRow());
                assertTrue(rows.isLast());
                rows.moveToInsertRow();
                rows.afterLast();
                assertEquals(0, rows.getRow());
                assertTrue(rows.isAfterLast());
                rows.moveToInsertRow();
                rows.beforeFirst();
                assertEquals(0, rows.getRow());
                assertTrue(rows.isBeforeFirst());
            }
        }
    }

    @Test
    void moveToCurrentRowWithoutInsertRow(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.executeUpdate(
                    "CREATE TABLE upd_values_move_current (id integer PRIMARY KEY, v integer)");
            stmt.executeUpdate("INSERT INTO upd_values_move_current VALUES (1, 1)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rows = upd.executeQuery(
                            "SELECT id, v FROM upd_values_move_current")) {
                assertTrue(rows.next());
                assertEquals(1, rows.getRow());
                // The pgjdbc probe records no error and no movement in this case.
                rows.moveToCurrentRow();
                assertEquals(1, rows.getRow());
                assertTrue(rows.isFirst());
                assertEquals(1, rows.getInt(2));
            }
        }
    }

    @Test
    void streams(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.executeUpdate("CREATE TABLE upd_values_streams "
                    + "(id integer PRIMARY KEY, v integer, s text, b bytea)");
            stmt.executeUpdate(
                    "INSERT INTO upd_values_streams VALUES (1, 1, 'a', '\\x0102'::bytea)");
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rows = upd.executeQuery(
                            "SELECT id, v, s, b FROM upd_values_streams")) {
                assertTrue(rows.next());
                // The pgjdbc probe records the short and null length streams accepted,
                // storing the prefix; getters keep the fetched row until updateRow.
                rows.updateAsciiStream(3, new ByteArrayInputStream("ab".getBytes(US_ASCII)), 10);
                assertEquals("a", rows.getString(3));
                rows.updateCharacterStream(3, new StringReader("cd"), 10);
                assertEquals("a", rows.getString(3));
                rows.updateBinaryStream(4, new ByteArrayInputStream(new byte[] {3, 4}), 10);
                assertArrayEquals(new byte[] {1, 2}, rows.getBytes(4));
                rows.updateAsciiStream(3, null, 5);
                assertEquals("a", rows.getString(3));
            }
        }
    }

    @Test
    void navigationDiscards(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = connection.createStatement()) {
            stmt.executeUpdate(
                    "CREATE TABLE upd_values_navigation (id integer PRIMARY KEY, v integer)");
            stmt.executeUpdate("INSERT INTO upd_values_navigation VALUES (1, 10), (2, 20)");
            // The pgjdbc probe records pending values surviving next()/absolute(): a later
            // updateRow applies them to the row now current. Design 4.2 says navigation
            // discards pending, which that record contradicts; UPD-03A owns the updateRow
            // effect, so only the fetched values and stored rows are asserted here.
            try (Statement upd = updatable(connection, TYPE_FORWARD_ONLY);
                    ResultSet rows = upd.executeQuery(
                            "SELECT id, v FROM upd_values_navigation ORDER BY id")) {
                assertTrue(rows.next());
                rows.updateInt(2, 55);
                assertTrue(rows.next());
                assertEquals(2, rows.getRow());
                assertEquals(20, rows.getInt(2));
            }
            assertEquals("10", queryString(connection,
                    "SELECT v FROM upd_values_navigation WHERE id = 1"));
            assertEquals("20", queryString(connection,
                    "SELECT v FROM upd_values_navigation WHERE id = 2"));
            try (Statement upd = updatable(connection, TYPE_SCROLL_INSENSITIVE);
                    ResultSet rows = upd.executeQuery(
                            "SELECT id, v FROM upd_values_navigation ORDER BY id")) {
                assertTrue(rows.next());
                rows.updateInt(2, 66);
                assertTrue(rows.absolute(2));
                assertEquals(2, rows.getRow());
                assertEquals(20, rows.getInt(2));
                assertFalse(rows.isFirst());
            }
            assertEquals("10", queryString(connection,
                    "SELECT v FROM upd_values_navigation WHERE id = 1"));
            assertEquals("20", queryString(connection,
                    "SELECT v FROM upd_values_navigation WHERE id = 2"));
        }
    }

    private static Statement updatable(Connection connection, int type) throws SQLException {
        return connection.createStatement(type, CONCUR_UPDATABLE);
    }

    private static void assertInvalidCursor(Executable call) {
        // The two drivers have the same exception type name in different packages.
        assertEquals("PSQLException", assertSqlState("24000", call).getClass().getSimpleName());
    }

    private static void assertInvalidColumn(Executable call) {
        // An index outside 1..columnCount is 22023 in the same exception class.
        assertEquals("PSQLException", assertSqlState("22023", call).getClass().getSimpleName());
    }
}
