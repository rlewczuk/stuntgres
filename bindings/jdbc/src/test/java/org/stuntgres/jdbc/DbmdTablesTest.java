package org.stuntgres.jdbc;

import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.io.IOException;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import java.sql.Statement;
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
class DbmdTablesTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/tables.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void allOfSchema(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "md1",
                    connection.getMetaData().getTables(null, "md1", "%", null));
        }
    }

    @Test
    void types(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db);
            rows.assertSection(EXPECTATIONS, "typesTable",
                    metadata.getTables(null, "md1", "%", new String[] {"TABLE"}));
            rows.assertSection(EXPECTATIONS, "typesView",
                    metadata.getTables(null, "md1", "%", new String[] {"VIEW"}));
            rows.assertSection(EXPECTATIONS, "typesIndex",
                    metadata.getTables(null, "md1", "%", new String[] {"INDEX"}));
            rows.assertSection(EXPECTATIONS, "typesSequence",
                    metadata.getTables(null, "md1", "%", new String[] {"SEQUENCE"}));
            rows.assertSection(EXPECTATIONS, "typesMaterializedView",
                    metadata.getTables(null, "md1", "%",
                            new String[] {"MATERIALIZED VIEW"}));
            rows.assertSection(EXPECTATIONS, "typesPartitionedTable",
                    metadata.getTables(null, "md1", "%",
                            new String[] {"PARTITIONED TABLE"}));
            rows.assertSection(EXPECTATIONS, "typesForeignTable",
                    metadata.getTables(null, "md1", "%", new String[] {"FOREIGN TABLE"}));
            rows.assertSection(EXPECTATIONS, "typesType",
                    metadata.getTables(null, "md1", "%", new String[] {"TYPE"}));
            rows.assertSection(EXPECTATIONS, "typesTableAndView",
                    metadata.getTables(null, "md1", "%", new String[] {"TABLE", "VIEW"}));
        }
    }

    @Test
    void typesEdge(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db);
            rows.assertSection(EXPECTATIONS, "typesEmpty",
                    metadata.getTables(null, "md1", "%", new String[0]));
            rows.assertSection(EXPECTATIONS, "typesUnknown",
                    metadata.getTables(null, "md1", "%", new String[] {"NOT A TYPE"}));
            rows.assertSection(EXPECTATIONS, "typesLowerCase",
                    metadata.getTables(null, "md1", "%", new String[] {"table"}));
        }
    }

    @Test
    void patterns(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db);
            rows.assertSection(EXPECTATIONS, "underEscaped",
                    metadata.getTables(null, "md1", "under\\_score", null));
            rows.assertSection(EXPECTATIONS, "underWildcard",
                    metadata.getTables(null, "md1", "under_score", null));
            rows.assertSection(EXPECTATIONS, "schemaMd2",
                    metadata.getTables(null, "Md2", null, null));
        }
    }

    @Test
    void temp(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaFixture.createTemp(connection);
            MetaRows.of(db)
                    .mask("^pg_temp_\\d+$", "pg_temp_<n>")
                    .assertSection(EXPECTATIONS, "temp",
                            connection.getMetaData().getTables(null, null, "md_temp", null));
        }
    }

    @Test
    void systemTable(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db);
            rows.assertSection(EXPECTATIONS, "systemTable",
                    metadata.getTables(null, "pg_catalog", "pg_class", null));
        }
    }

    // The stuntgres engine keeps no pg_class rows for system catalog indexes, so this case
    // is skipped in server mode until catalog part PG18-CAT-SYSTEM-INDEX-ROOTS lands.
    @Test
    @Modes({Mode.REFERENCE, Mode.ORACLE})
    void systemIndex(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db);
            rows.assertSection(EXPECTATIONS, "systemIndex",
                    metadata.getTables(null, "pg_catalog", "pg_class_oid_index",
                            new String[] {"SYSTEM INDEX"}));
        }
    }

    @Test
    void hideUnprivileged(TestDatabase db) throws SQLException, IOException {
        Properties extra = new Properties();
        extra.setProperty("hideUnprivilegedObjects", "true");
        try (Connection connection = db.connect(extra)) {
            update(connection, "SET ROLE md_reader");
            MetaRows.of(db).assertSection(EXPECTATIONS, "hideUnprivileged",
                    connection.getMetaData().getTables(null, "md1", "%", null));
        }
    }

    @Test
    void emptyCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db);
            rows.assertSection(EXPECTATIONS, "emptyCatalog",
                    metadata.getTables("", "md1", "%", null));
            rows.assertSection(EXPECTATIONS, "md1",
                    metadata.getTables(db.name(), "md1", "%", null));
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            // Resolve the cached catalog first so the foreign-catalog answer needs no query.
            connection.getCatalog();
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertSqlState("25P02", () -> metadata.getTables(null, "md1", "%", null));
            assertSqlState("25P02", () -> metadata.getTables(db.name(), "md1", "%", null));
            MetaRows.of(db).assertSection(EXPECTATIONS, "emptyCatalog",
                    metadata.getTables("", "md1", "%", null));
        }
    }
}