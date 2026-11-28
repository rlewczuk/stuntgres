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

/** Compares {@code getIndexInfo} with the shared expectation sections. */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdIndexesTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/indexes.txt";

    private static final String HEADER =
            "TABLE_CAT:12|TABLE_SCHEM:12|TABLE_NAME:12|NON_UNIQUE:-7|INDEX_QUALIFIER:12"
                    + "|INDEX_NAME:12|TYPE:4|ORDINAL_POSITION:4|COLUMN_NAME:12"
                    + "|ASC_OR_DESC:12|CARDINALITY:7|PAGES:4|FILTER_CONDITION:12|REMARKS:12";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void child(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).maskColumn("CARDINALITY").maskColumn("PAGES")
                    .assertSection(EXPECTATIONS, "child",
                            indexes(connection, null, "md1", "child", false, false));
        }
    }

    @Test
    void uniqueOnly(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows rows = MetaRows.of(db).maskColumn("CARDINALITY").maskColumn("PAGES");
            assertAll(
                    () -> rows.assertSection(EXPECTATIONS, "uniqueOnly",
                            indexes(connection, null, "md1", "child", true, false)),
                    () -> rows.assertSection(EXPECTATIONS, "uniqueOnly",
                            indexes(connection, null, "md1", "child", true, true)));
        }
    }

    @Test
    void partitioned(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).maskColumn("CARDINALITY").maskColumn("PAGES")
                    .assertSection(EXPECTATIONS, "partitioned",
                            indexes(connection, null, "md1", "part", false, false));
        }
    }

    @Test
    void constraintIndex(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).maskColumn("CARDINALITY").maskColumn("PAGES")
                    .assertSection(EXPECTATIONS, "constraintIndex",
                            indexes(connection, null, "md1", "parent", false, false));
        }
    }

    @Test
    void statistics(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                ResultSet rows = indexes(connection, null, "md1", "child", false, false)) {
            int count = 0;
            while (rows.next()) {
                String index = rows.getString("INDEX_NAME");
                Object cardinality = rows.getObject("CARDINALITY");
                assertFalse(rows.wasNull(), "CARDINALITY of " + index);
                Object pages = rows.getObject("PAGES");
                assertFalse(rows.wasNull(), "PAGES of " + index);
                assertTrue(cardinality instanceof Number, "CARDINALITY type of " + index);
                assertTrue(pages instanceof Number, "PAGES type of " + index);
                count++;
            }
            assertTrue(count > 0, "md1.child indexes");
        }
    }

    @Test
    void exactOrPattern(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            MetaRows rows = MetaRows.of(db);
            assertAll(
                    () -> assertEquals(HEADER, rows.render(indexes(connection, null, "md1",
                            "under_score", false, false)), "under_score"),
                    () -> assertEquals(HEADER, rows.render(indexes(connection, null, "md1",
                            "underXscore", false, false)), "underXscore"),
                    () -> assertEquals(HEADER, rows.render(indexes(connection, null, "md1",
                            "child%", false, false)), "child%"));
            try (ResultSet found = indexes(connection, null, "md1", "nokey", false, false)) {
                assertTrue(found.next(), "nokey_a_key row");
                assertEquals("md1", found.getString("TABLE_SCHEM"));
                assertEquals("nokey", found.getString("TABLE_NAME"));
                assertFalse(found.getBoolean("NON_UNIQUE"), "NON_UNIQUE");
                assertNull(found.getString("INDEX_QUALIFIER"), "INDEX_QUALIFIER");
                assertEquals("nokey_a_key", found.getString("INDEX_NAME"));
                assertEquals(3, found.getInt("TYPE"), "TYPE");
                assertEquals(1, found.getInt("ORDINAL_POSITION"), "ORDINAL_POSITION");
                assertEquals("a", found.getString("COLUMN_NAME"));
                assertEquals("A", found.getString("ASC_OR_DESC"));
                assertNull(found.getString("FILTER_CONDITION"), "FILTER_CONDITION");
                assertNull(found.getString("REMARKS"), "REMARKS");
                assertFalse(found.next(), "second row");
            }
            assertTrue(rows.render(indexes(connection, null, "md1", "nokey", false, false))
                    .startsWith(HEADER + "\n"), "nokey header");
        }
    }

    @Test
    void emptyCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "emptyCatalog",
                            indexes(connection, "", "md1", "child", false, false)),
                    () -> MetaRows.of(db).maskColumn("CARDINALITY").maskColumn("PAGES")
                            .assertSection(EXPECTATIONS, "child",
                                    indexes(connection, db.name(), "md1", "child",
                                            false, false)));
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            connection.getCatalog();
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            SQLException failure = assertSqlState("25P02",
                    () -> metadata.getIndexInfo(null, "md1", "child", false, false));
            assertEquals("PSQLException", failure.getClass().getSimpleName(), "getIndexInfo");
            MetaRows.of(db).assertSection(EXPECTATIONS, "emptyCatalog",
                    metadata.getIndexInfo("", "md1", "child", false, false));
            connection.rollback();
            MetaRows.of(db).maskColumn("CARDINALITY").maskColumn("PAGES")
                    .assertSection(EXPECTATIONS, "child",
                            metadata.getIndexInfo(null, "md1", "child", false, false));
        }
    }

    private static ResultSet indexes(Connection connection, String catalog, String schema,
            String table, boolean unique, boolean approximate) throws SQLException {
        return connection.getMetaData().getIndexInfo(catalog, schema, table, unique, approximate);
    }
}