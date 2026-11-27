package org.stuntgres.jdbc;

import static java.sql.ResultSet.CONCUR_READ_ONLY;
import static java.sql.ResultSet.TYPE_FORWARD_ONLY;
import static java.sql.ResultSet.TYPE_SCROLL_INSENSITIVE;
import static java.sql.Statement.NO_GENERATED_KEYS;
import static java.sql.Statement.RETURN_GENERATED_KEYS;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Types;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class StatementKeysTest {
    private static final String CREATE = "CREATE TEMP TABLE k (id serial PRIMARY KEY, v text)";
    private static final String INSERT = "INSERT INTO k(v) VALUES ('b')";

    @Test
    void returnGeneratedKeys(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            s.executeUpdate(CREATE);
            assertEquals(1, s.executeUpdate(INSERT, RETURN_GENERATED_KEYS));
            try (ResultSet keys = s.getGeneratedKeys()) {
                assertEquals(2, keys.getMetaData().getColumnCount());
                assertTrue(keys.next());
                assertEquals(1, keys.getInt(1));
                assertEquals("b", keys.getString(2));
                assertFalse(keys.next());
            }
        }
    }

    @Test
    void columnNames(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            s.executeUpdate(CREATE);
            String[] names = {"id"};
            assertEquals(1, s.executeUpdate(INSERT, names));
            assertSingleKey(s, 1);
            assertFalse(s.execute(INSERT, names));
            assertEquals(1, s.getUpdateCount());
            assertSingleKey(s, 2);
            assertEquals(1L, s.executeLargeUpdate(INSERT, names));
            assertSingleKey(s, 3);
        }
    }

    @Test
    void quotedNames(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            s.executeUpdate("CREATE TEMP TABLE k (\"V x\" text, \"V\"\"y\" text)");
            assertEquals(1, s.executeUpdate("INSERT INTO k VALUES ('b', 'c')",
                    new String[] {"V x", "V\"y"}));
            try (ResultSet keys = s.getGeneratedKeys()) {
                var columns = keys.getMetaData();
                assertEquals(2, columns.getColumnCount());
                assertEquals("V x", columns.getColumnLabel(1));
                assertEquals("V\"y", columns.getColumnLabel(2));
                assertTrue(keys.next());
                assertEquals("b", keys.getString(1));
                assertEquals("c", keys.getString(2));
                assertFalse(keys.next());
            }
        }
        Properties options = new Properties();
        options.setProperty("quoteReturningIdentifiers", "false");
        try (Connection c = db.connect(options); Statement s = c.createStatement()) {
            s.executeUpdate(CREATE);
            assertEquals(1, s.executeUpdate(INSERT, new String[] {"ID"}));
            assertSingleKey(s, 1);
        }
    }

    @Test
    void columnIndexes(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            s.executeUpdate(CREATE);
            int[] indexes = {1};
            assertSqlState("0A000", () -> s.executeUpdate(INSERT, indexes));
            assertSqlState("0A000", () -> s.execute(INSERT, indexes));
            assertSqlState("0A000", () -> s.executeLargeUpdate(INSERT, indexes));
            int[] noIndexes = {};
            assertEquals(1, s.executeUpdate(INSERT, noIndexes));
            assertNoKeys(s);
            assertFalse(s.execute(INSERT, noIndexes));
            assertEquals(1, s.getUpdateCount());
            assertNoKeys(s);
            assertEquals(1L, s.executeLargeUpdate(INSERT, noIndexes));
            assertNoKeys(s);
            try (ResultSet rows = s.executeQuery("SELECT count(*) FROM k")) {
                assertTrue(rows.next());
                assertEquals(3, rows.getInt(1));
            }
        }
    }

    @Test
    void noKeysRequested(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            assertNoKeys(s);
            s.executeUpdate(CREATE);
            assertEquals(1, s.executeUpdate(INSERT));
            assertNoKeys(s);
            assertEquals(1, s.executeUpdate(INSERT, new String[0]));
            assertNoKeys(s);
        }
    }

    @Test
    void noGeneratedKeysConstant(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            s.executeUpdate(CREATE);
            assertEquals(1, s.executeUpdate(INSERT, NO_GENERATED_KEYS));
            assertNoKeys(s);
            assertSqlState("22023", () -> s.executeUpdate(INSERT, 7));
            assertSqlState("22023", () -> s.execute(INSERT, 7));
            assertSqlState("22023", () -> s.executeLargeUpdate(INSERT, 7));
            assertFalse(s.execute(INSERT, NO_GENERATED_KEYS));
            assertNoKeys(s);
            assertEquals(1L, s.executeLargeUpdate(INSERT, RETURN_GENERATED_KEYS));
            try (ResultSet keys = s.getGeneratedKeys()) {
                assertEquals(2, keys.getMetaData().getColumnCount());
                assertTrue(keys.next());
                assertEquals(3, keys.getInt(1));
                assertFalse(keys.next());
            }
        }
    }

    @Test
    void notADmlStatement(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            assertTrue(s.execute("SELECT 1", RETURN_GENERATED_KEYS));
            assertNoKeys(s);
            try (ResultSet rows = s.getResultSet()) {
                assertTrue(rows.next());
                assertEquals(1, rows.getInt(1));
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void ownReturningClause(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            s.executeUpdate(CREATE);
            assertFalse(s.execute(INSERT + " RETURNING id", RETURN_GENERATED_KEYS));
            assertEquals(1, s.getUpdateCount());
            assertSingleKey(s, 1);
        }
    }

    @Test
    void multiRowInsert(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            s.executeUpdate(CREATE);
            assertEquals(3, s.executeUpdate("INSERT INTO k(v) VALUES ('b'), ('c'), ('d')",
                    RETURN_GENERATED_KEYS));
            try (ResultSet keys = s.getGeneratedKeys()) {
                for (int id = 1; id <= 3; id++) {
                    assertTrue(keys.next());
                    assertEquals(id, keys.getInt(1));
                }
                assertFalse(keys.next());
            }
        }
    }

    @Test
    void keysAreReplaced(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            s.executeUpdate(CREATE);
            assertEquals(1, s.executeUpdate(INSERT, RETURN_GENERATED_KEYS));
            try (ResultSet prior = s.getGeneratedKeys()) {
                assertTrue(prior.next());
                assertEquals(1, prior.getInt(1));
                assertEquals(1, s.executeUpdate(INSERT));
                assertTrue(prior.isClosed());
                assertNoKeys(s);
            }
        }
    }

    @Test
    void updateAndDelete(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            s.executeUpdate(CREATE);
            s.executeUpdate(INSERT);
            assertEquals(1, s.executeUpdate("UPDATE k SET v = 'changed' WHERE id = 1",
                    RETURN_GENERATED_KEYS));
            try (ResultSet keys = s.getGeneratedKeys()) {
                assertTrue(keys.next());
                assertEquals(1, keys.getInt(1));
                assertEquals("changed", keys.getString(2));
                assertFalse(keys.next());
            }
            assertEquals(1L, s.executeLargeUpdate("DELETE FROM k WHERE id = 1",
                    RETURN_GENERATED_KEYS));
            try (ResultSet keys = s.getGeneratedKeys()) {
                assertTrue(keys.next());
                assertEquals(1, keys.getInt(1));
                assertEquals("changed", keys.getString(2));
                assertFalse(keys.next());
            }
            assertEquals(0, s.executeUpdate("DELETE FROM k WHERE id = 1", RETURN_GENERATED_KEYS));
            try (ResultSet keys = s.getGeneratedKeys()) {
                assertSame(keys, s.getGeneratedKeys());
                assertEquals(2, keys.getMetaData().getColumnCount());
                assertFalse(keys.next());
            }
        }
    }

    @Test
    void keysResultSetIsScrollable(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            try (ResultSet empty = s.getGeneratedKeys(); ResultSet other = s.getGeneratedKeys()) {
                assertNotSame(empty, other);
                assertEquals(TYPE_FORWARD_ONLY, empty.getType());
                assertEquals(TYPE_FORWARD_ONLY, other.getType());
                assertEquals(0, empty.getMetaData().getColumnCount());
                assertEquals(0, other.getMetaData().getColumnCount());
                assertFalse(empty.next());
                assertFalse(other.next());
            }
            s.executeUpdate(CREATE);
            assertEquals(1, s.executeUpdate(INSERT, RETURN_GENERATED_KEYS));
            try (ResultSet keys = s.getGeneratedKeys()) {
                assertSame(keys, s.getGeneratedKeys());
                assertSame(s, keys.getStatement());
                assertEquals(TYPE_FORWARD_ONLY, keys.getType());
                assertEquals(2, keys.getMetaData().getColumnCount());
                assertTrue(keys.next());
                assertEquals(1, keys.getInt(1));
                assertEquals("b", keys.getString(2));
                assertFalse(keys.next());
            }
            try (Statement scroll = c.createStatement(TYPE_SCROLL_INSENSITIVE, CONCUR_READ_ONLY)) {
                assertEquals(1, scroll.executeUpdate("INSERT INTO k(id, v) VALUES (4, 'e')",
                        RETURN_GENERATED_KEYS));
                try (ResultSet keys = scroll.getGeneratedKeys()) {
                    assertEquals(TYPE_SCROLL_INSENSITIVE, keys.getType());
                    assertTrue(keys.last());
                    assertEquals(4, keys.getInt(1));
                }
            }
        }
    }

    @Test
    void closedStatement(TestDatabase db) throws SQLException {
        try (Connection c = db.connect()) {
            Statement s = c.createStatement();
            s.close();
            assertSqlState("55000", s::getGeneratedKeys);
        }
    }

    @Test
    void compositeUpdatesKeepOrdinaryResults(TestDatabase db) throws SQLException {
        try (Connection c = db.connect(); Statement s = c.createStatement()) {
            s.executeUpdate("CREATE TEMP TABLE key_rows (id int)");
            assertEquals(-1, s.executeUpdate("INSERT INTO key_rows VALUES (1) RETURNING id;"
                    + " INSERT INTO key_rows VALUES (2) RETURNING id", RETURN_GENERATED_KEYS));
            try (ResultSet keys = s.getGeneratedKeys(); ResultSet other = s.getGeneratedKeys()) {
                assertNotSame(keys, other);
                assertEquals(0, keys.getMetaData().getColumnCount());
                assertEquals(0, other.getMetaData().getColumnCount());
                assertFalse(keys.next());
                assertFalse(other.next());
            }
            assertReturningId(s, 1);
            assertTrue(s.getMoreResults());
            assertReturningId(s, 2);
            assertFalse(s.getMoreResults());
            assertNull(s.getResultSet());
            assertEquals(-1, s.getUpdateCount());

            assertEquals(0L, s.executeLargeUpdate("CREATE TEMP TABLE count_rows (id int);"
                    + " INSERT INTO count_rows VALUES (3) RETURNING id", new String[] {"id"}));
            assertNull(s.getResultSet());
            assertEquals(0L, s.getLargeUpdateCount());
            assertNoKeys(s);
            assertTrue(s.getMoreResults());
            assertReturningId(s, 3);
            assertFalse(s.getMoreResults());
            assertNull(s.getResultSet());
            assertEquals(-1L, s.getLargeUpdateCount());
        }
    }

    private static void assertReturningId(Statement s, int id) throws SQLException {
        assertEquals(-1, s.getUpdateCount());
        assertEquals(-1L, s.getLargeUpdateCount());
        ResultSet rows = s.getResultSet();
        assertNotNull(rows);
        var columns = rows.getMetaData();
        assertEquals(1, columns.getColumnCount());
        assertEquals("id", columns.getColumnLabel(1));
        assertEquals(Types.INTEGER, columns.getColumnType(1));
        assertTrue(rows.next());
        assertEquals(id, rows.getInt(1));
        assertFalse(rows.next());
    }

    private static void assertSingleKey(Statement s, int id) throws SQLException {
        try (ResultSet keys = s.getGeneratedKeys()) {
            var columns = keys.getMetaData();
            assertEquals(1, columns.getColumnCount());
            assertEquals("id", columns.getColumnLabel(1));
            assertTrue(keys.next());
            assertEquals(id, keys.getInt(1));
            assertFalse(keys.next());
        }
    }

    private static void assertNoKeys(Statement s) throws SQLException {
        try (ResultSet keys = s.getGeneratedKeys()) {
            assertEquals(0, keys.getMetaData().getColumnCount());
            assertFalse(keys.next());
        }
    }
}
