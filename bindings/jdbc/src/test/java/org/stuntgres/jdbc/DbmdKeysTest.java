package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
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

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdKeysTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/keys.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    private static MetaRows kept(TestDatabase db) {
        return MetaRows.of(db).keep("TABLE_SCHEM", "md1", "Md2");
    }

    @Test
    void pkChild(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            kept(db).assertSection(EXPECTATIONS, "pkChild",
                    metadata.getPrimaryKeys(null, "md1", "child"));
        }
    }

    @Test
    void pkAll(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            kept(db).assertSection(EXPECTATIONS, "pkAll",
                    metadata.getPrimaryKeys(null, null, null));
        }
    }

    @Test
    void pkExactOrPattern(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "pkEmpty",
                            metadata.getPrimaryKeys(null, "md1", "under_score")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "pkEmpty",
                            metadata.getPrimaryKeys(null, "md_", "parent")));
        }
    }

    @Test
    void pkNone(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows.of(db).assertSection(EXPECTATIONS, "pkEmpty",
                    metadata.getPrimaryKeys(null, "md1", "nokey"));
        }
    }

    @Test
    void bestRow(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "bestRowChild",
                            metadata.getBestRowIdentifier(null, "md1", "child",
                                    DatabaseMetaData.bestRowSession, true)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "bestRowTemporary",
                            metadata.getBestRowIdentifier(null, "md1", "child",
                                    DatabaseMetaData.bestRowTemporary, true)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "bestRowTransaction",
                            metadata.getBestRowIdentifier(null, "md1", "child",
                                    DatabaseMetaData.bestRowTransaction, true)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "bestRowChild",
                            metadata.getBestRowIdentifier(null, "md1", "child",
                                    DatabaseMetaData.bestRowSession, false)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "rowEmpty",
                            metadata.getBestRowIdentifier(null, "md1", "nokey",
                                    DatabaseMetaData.bestRowSession, true)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "rowEmpty",
                            metadata.getBestRowIdentifier(null, "md_", "child",
                                    DatabaseMetaData.bestRowSession, true)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "rowEmpty",
                            metadata.getBestRowIdentifier(null, "md1", "chil_",
                                    DatabaseMetaData.bestRowSession, true)));
        }
    }

    @Test
    void versionColumns(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "versionColumns",
                            metadata.getVersionColumns(null, "md1", "child")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "versionColumns",
                            metadata.getVersionColumns(null, "md1", "no_such_table")));
        }
    }

    @Test
    void emptyCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "pkEmpty",
                            metadata.getPrimaryKeys("", null, null)),
                    () -> kept(db).assertSection(EXPECTATIONS, "pkAll",
                            metadata.getPrimaryKeys(db.name(), null, null)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "rowEmpty",
                            metadata.getBestRowIdentifier("", "md1", "child",
                                    DatabaseMetaData.bestRowSession, true)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "bestRowChild",
                            metadata.getBestRowIdentifier(db.name(), "md1", "child",
                                    DatabaseMetaData.bestRowSession, true)),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "rowEmpty",
                            metadata.getVersionColumns("", "md1", "child")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "versionColumns",
                            metadata.getVersionColumns(db.name(), "md1", "child")));
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            // Caches pgjdbc's catalog so the later version call sends no statement.
            MetaRows.of(db).assertSection(EXPECTATIONS, "versionColumns",
                    metadata.getVersionColumns(null, "md1", "child"));
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            assertSqlState("25P02",
                    () -> metadata.getPrimaryKeys(null, "md1", "child"));
            assertSqlState("25P02", () -> metadata.getBestRowIdentifier(
                    null, "md1", "child", DatabaseMetaData.bestRowSession, true));
            MetaRows.of(db).assertSection(EXPECTATIONS, "versionColumns",
                    metadata.getVersionColumns(null, "md1", "child"));
            connection.rollback();
        }
    }
}