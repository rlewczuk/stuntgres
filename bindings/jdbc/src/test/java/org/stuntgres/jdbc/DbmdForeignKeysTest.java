package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.MetaFixture;
import org.stuntgres.testing.MetaRows;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** Compares the foreign-key metadata methods with the shared expectation sections. */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdForeignKeysTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/foreignkeys.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    private static MetaRows fixture(TestDatabase db) {
        return MetaRows.of(db)
                .keep("PKTABLE_SCHEM", "md1", "Md2")
                .keep("FKTABLE_SCHEM", "md1", "Md2");
    }

    @Test
    void importedChild(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows.of(db).assertSection(EXPECTATIONS, "importedChild",
                    metadata.getImportedKeys(null, "md1", "child"));
        }
    }

    @Test
    void importedOtherSchema(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows.of(db).assertSection(EXPECTATIONS, "importedOtherSchema",
                    metadata.getImportedKeys(null, "Md2", "T2"));
        }
    }

    @Test
    void exportedParent(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows.of(db).assertSection(EXPECTATIONS, "exportedParent",
                    metadata.getExportedKeys(null, "md1", "parent"));
        }
    }

    @Test
    void exportedSelf(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows.of(db).assertSection(EXPECTATIONS, "exportedSelf",
                    metadata.getExportedKeys(null, "md1", "child"));
        }
    }

    @Test
    void cross(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "cross",
                            metadata.getCrossReference(null, "md1", "parent", null, "md1",
                                    "child")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "crossT2",
                            metadata.getCrossReference(null, "md1", "parent", null, "Md2",
                                    "T2")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "crossNoKey",
                            metadata.getCrossReference(null, "md1", "child", null, "md1",
                                    "parent")));
        }
    }

    @Test
    void nullArguments(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = fixture(db);
            assertAll(
                    () -> rows.assertSection(EXPECTATIONS, "importedChild",
                            metadata.getImportedKeys(null, null, "child")),
                    () -> rows.assertSection(EXPECTATIONS, "exportedParent",
                            metadata.getExportedKeys(null, null, "parent")),
                    () -> rows.assertSection(EXPECTATIONS, "exportedNoTable",
                            metadata.getExportedKeys(null, null, null)));
        }
    }

    @Test
    void exactOrPattern(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows.of(db).assertSection(EXPECTATIONS, "exactOrPattern",
                    metadata.getImportedKeys(null, "md1", "chil_"));
        }
    }

    @Test
    void emptyCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db);
            assertAll(
                    () -> rows.assertSection(EXPECTATIONS, "emptyColumns",
                            metadata.getImportedKeys("", "md1", "child")),
                    () -> rows.assertSection(EXPECTATIONS, "emptyColumns",
                            metadata.getExportedKeys("", "md1", "parent")),
                    () -> rows.assertSection(EXPECTATIONS, "emptyColumns",
                            metadata.getCrossReference("", "md1", "parent", "", "md1",
                                    "child")),
                    () -> rows.assertSection(EXPECTATIONS, "emptyColumns",
                            metadata.getCrossReference("", "md1", "parent", null, "md1",
                                    "child")),
                    () -> rows.assertSection(EXPECTATIONS, "importedChild",
                            metadata.getImportedKeys(db.name(), "md1", "child")),
                    () -> rows.assertSection(EXPECTATIONS, "exportedParent",
                            metadata.getExportedKeys(db.name(), "md1", "parent")),
                    () -> rows.assertSection(EXPECTATIONS, "cross",
                            metadata.getCrossReference(db.name(), "md1", "parent",
                                    db.name(), "md1", "child")));
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows.of(db).assertSection(EXPECTATIONS, "emptyColumns",
                    metadata.getImportedKeys("", "md1", "child"));
            connection.setAutoCommit(false);
            assertFailedCall("SELECT 1/0", "22012",
                    () -> statement.execute("SELECT 1/0"));
            assertAll(
                    () -> assertFailedCall("getImportedKeys", "25P02",
                            () -> metadata.getImportedKeys(null, "md1", "child")),
                    () -> assertFailedCall("getExportedKeys", "25P02",
                            () -> metadata.getExportedKeys(null, "md1", "parent")),
                    () -> assertFailedCall("getCrossReference", "25P02",
                            () -> metadata.getCrossReference(null, "md1", "parent", null,
                                    "md1", "child")));
            MetaRows rows = MetaRows.of(db);
            assertAll(
                    () -> rows.assertSection(EXPECTATIONS, "emptyColumns",
                            metadata.getImportedKeys("", "md1", "child")),
                    () -> rows.assertSection(EXPECTATIONS, "emptyColumns",
                            metadata.getExportedKeys("", "md1", "parent")),
                    () -> rows.assertSection(EXPECTATIONS, "emptyColumns",
                            metadata.getCrossReference("", "md1", "parent", null, "md1",
                                    "child")));
        }
    }

    private static void assertFailedCall(String name, String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName(),
                name);
    }
}