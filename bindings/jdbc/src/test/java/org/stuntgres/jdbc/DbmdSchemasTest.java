package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.io.IOException;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Types;
import java.util.ArrayList;
import java.util.List;
import java.util.Properties;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.MetaFixture;
import org.stuntgres.testing.MetaRows;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdSchemasTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/schemas.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    private static MetaRows keptSchemas(TestDatabase db) {
        return MetaRows.of(db).keep("TABLE_SCHEM", "md1", "Md2", "public", "pg_catalog",
                "information_schema");
    }

    @Test
    void schemasAll(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            keptSchemas(db).assertSection(EXPECTATIONS, "all", metadata.getSchemas());
        }
    }

    @Test
    void schemasPattern(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db);
            rows.assertSection(EXPECTATIONS, "mdPattern", metadata.getSchemas(null, "md%"));
            rows.assertSection(EXPECTATIONS, "mixedCasePattern", metadata.getSchemas(null, "Md_"));
            rows.assertSection(EXPECTATIONS, "emptyPattern", metadata.getSchemas(null, ""));
        }
    }

    @Test
    void schemasNoToast(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                ResultSet rows = connection.getMetaData().getSchemas()) {
            boolean seen = false;
            while (rows.next()) {
                seen = true;
                assertNotEquals("pg_toast", rows.getString(1), "schema " + rows.getString(1));
            }
            assertTrue(seen, "at least one schema");
        }
    }

    @Test
    void schemasTemp(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaFixture.createTemp(connection);
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows.of(db)
                    .mask("^pg_temp_\\d+$", "pg_temp_<n>")
                    .mask("^pg_toast_temp_\\d+$", "pg_toast_temp_<n>")
                    .assertSection(EXPECTATIONS, "temp", metadata.getSchemas(null, "pg%temp_%"));
        }
    }

    @Test
    void catalogs(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                ResultSet rows = connection.getMetaData().getCatalogs()) {
            ResultSetMetaData columns = rows.getMetaData();
            assertEquals("TABLE_CAT", columns.getColumnLabel(1));
            assertEquals(Types.VARCHAR, columns.getColumnType(1));
            List<String> names = new ArrayList<>();
            while (rows.next()) {
                names.add(rows.getString(1));
            }
            assertTrue(names.contains(db.name()), "own database in " + names);
            for (int i = 1; i < names.size(); i++) {
                assertTrue(names.get(i - 1).compareTo(names.get(i)) < 0,
                        names.get(i - 1) + " before " + names.get(i));
            }
        }
    }

    @Test
    void tableTypes(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "tableTypes",
                    connection.getMetaData().getTableTypes());
        }
    }

    @Test
    void hideUnprivileged(TestDatabase db) throws SQLException, IOException {
        Properties extra = new Properties();
        extra.setProperty("hideUnprivilegedObjects", "true");
        try (Connection connection = db.connect(extra)) {
            update(connection, "SET ROLE md_reader");
            DatabaseMetaData metadata = connection.getMetaData();
            keptSchemas(db).assertSection(EXPECTATIONS, "hideUnprivileged",
                    metadata.getSchemas());
        }
    }

    @Test
    void emptyCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows.of(db).assertSection(EXPECTATIONS, "emptyCatalog",
                    metadata.getSchemas("", null));
            keptSchemas(db).assertSection(EXPECTATIONS, "all",
                    metadata.getSchemas(db.name(), null));
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertSqlState("25P02", metadata::getSchemas);
            assertSqlState("25P02", () -> metadata.getSchemas(null, "md%"));
            assertSqlState("25P02", metadata::getCatalogs);
            assertSqlState("25P02", () -> metadata.getSchemas("", null));
            MetaRows.of(db).assertSection(EXPECTATIONS, "tableTypes", metadata.getTableTypes());
        }
    }
}