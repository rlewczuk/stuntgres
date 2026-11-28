package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.MetaFixture;
import org.stuntgres.testing.MetaRows;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** Compares {@code getColumns} with the shared expectation sections. */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdColumnsTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/columns.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void allTypes(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "alltypes",
                    columns(connection, null, "md1", "alltypes", "%"));
        }
    }

    @Test
    void child(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "child",
                    columns(connection, null, "md1", "child", null));
        }
    }

    @Test
    void comments(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                ResultSet rows = columns(connection, null, "md1", "parent", null)) {
            assertTrue(rows.next(), "id column");
            assertEquals("id", rows.getString("COLUMN_NAME"));
            assertNull(rows.getString("REMARKS"), "id REMARKS");

            assertTrue(rows.next(), "code column");
            assertEquals("code", rows.getString("COLUMN_NAME"));
            assertNull(rows.getString("REMARKS"), "code REMARKS");

            assertTrue(rows.next(), "region column");
            assertEquals("region", rows.getString("COLUMN_NAME"));
            assertNull(rows.getString("REMARKS"), "region REMARKS");

            assertTrue(rows.next(), "note column");
            assertEquals("note", rows.getString("COLUMN_NAME"));
            assertEquals("a note", rows.getString("REMARKS"), "note REMARKS");
            assertFalse(rows.next(), "unexpected parent column");
        }
    }

    @Test
    void dropped(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                ResultSet rows = columns(connection, null, "md1", "dropcol", null)) {
            assertTrue(rows.next(), "a column");
            assertEquals("a", rows.getString("COLUMN_NAME"));
            assertEquals(1, rows.getInt("ORDINAL_POSITION"), "a ordinal");

            assertTrue(rows.next(), "c column");
            assertEquals("c", rows.getString("COLUMN_NAME"));
            assertEquals(2, rows.getInt("ORDINAL_POSITION"), "c ordinal");

            assertFalse(rows.next(), "dropped column b");
        }
    }

    @Test
    void patterns(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS,
                            "patternEscapedUnderscore",
                            columns(connection, null, "md1", "Mixed Case", "a\\_b")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "patternUnderscore",
                            columns(connection, null, "md1", "Mixed Case", "a_b")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "patternEscapedPercent",
                            columns(connection, null, "md1", "Mixed Case", "a\\%b")));
        }
    }

    @Test
    void relationKinds(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "relationView",
                            columns(connection, null, "md1", "v\\_parent", null)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "relationMatview",
                            columns(connection, null, "md1", "mv\\_parent", null)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "relationPartitioned",
                            columns(connection, null, "md1", "part", null)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "relationForeign",
                            columns(connection, null, "md1", "ft", null)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "relationComposite",
                            columns(connection, null, "md1", "pair", null)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "relationIndex",
                            columns(connection, null, "md1", "child\\_code\\_idx", null)));
        }
    }

    @Test
    void twoSchemas(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).keep("TABLE_SCHEM", "Md2", "md1").assertSection(EXPECTATIONS,
                    "twoSchemas", columns(connection, null, null, "parent", null));
        }
    }

    @Test
    void emptyCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "emptyCatalog",
                            columns(connection, "", "md1", "alltypes", "%")),
                    () -> MetaRows.of(db).keep("TABLE_SCHEM", "Md2", "md1")
                            .assertSection(EXPECTATIONS, "parent",
                                    columns(connection, db.name(), null, "parent", null)),
                    () -> MetaRows.of(db).keep("TABLE_SCHEM", "Md2", "md1")
                            .assertSection(EXPECTATIONS, "parent",
                                    columns(connection, null, null, "parent", null)));
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            SQLException failure = assertSqlState("25P02",
                    () -> metadata.getColumns(null, "md1", "alltypes", "%"));
            assertEquals("PSQLException", failure.getClass().getSimpleName(), "getColumns");
            connection.rollback();
            assertEquals(7, countRows(metadata.getColumns(null, "md1", "child", null)),
                    "md1.child columns after rollback");
        }
    }

    private static ResultSet columns(Connection connection, String catalog, String schema,
            String table, String column) throws SQLException {
        return connection.getMetaData().getColumns(catalog, schema, table, column);
    }

    private static int countRows(ResultSet rows) throws SQLException {
        try (rows) {
            int count = 0;
            while (rows.next()) {
                count++;
            }
            return count;
        }
    }
}