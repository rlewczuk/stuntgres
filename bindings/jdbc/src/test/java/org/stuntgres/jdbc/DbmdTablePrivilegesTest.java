package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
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

/** Compares {@code getTablePrivileges} with the shared expectation sections. */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdTablePrivilegesTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/tableprivileges.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void parent(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "parent",
                    privileges(connection, null, "md1", "parent"));
        }
    }

    @Test
    void noAcl(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "noAcl",
                    privileges(connection, null, "md1", "child"));
        }
    }

    @Test
    void publicGrant(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "publicGrant",
                    privileges(connection, null, "md1", "v\\_parent"));
        }
    }

    @Test
    void revoked(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "revoked",
                    privileges(connection, null, "md1", "nokey"));
        }
    }

    @Test
    void pattern(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "patternPar",
                    privileges(connection, null, "md1", "par%"));
        }
    }

    @Test
    void orderAcrossSchemas(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).keep("TABLE_SCHEM", "Md2", "md1")
                    .assertSection(EXPECTATIONS, "orderAcrossSchemas",
                            privileges(connection, null, null, "parent"));
        }
    }

    @Test
    void relationKinds(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "relationSequence",
                            privileges(connection, null, "md1", "seq1")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "relationMatview",
                            privileges(connection, null, "md1", "mv\\_parent")));
        }
    }

    @Test
    void emptyCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "emptyCatalog",
                            metadata.getTablePrivileges("", "md1", "parent")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "parent",
                            metadata.getTablePrivileges(db.name(), "md1", "parent")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "parent",
                            metadata.getTablePrivileges(null, "md1", "parent")));
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            // Resolve the cached catalog first so the empty answer needs no query.
            connection.getCatalog();
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            SQLException failure = assertSqlState("25P02",
                    () -> metadata.getTablePrivileges(null, "md1", "parent"));
            assertEquals("PSQLException", failure.getClass().getSimpleName(),
                    "getTablePrivileges");
            MetaRows.of(db).assertSection(EXPECTATIONS, "emptyCatalog",
                    metadata.getTablePrivileges("", "md1", "parent"));
            connection.rollback();
            MetaRows.of(db).assertSection(EXPECTATIONS, "parent",
                    metadata.getTablePrivileges(null, "md1", "parent"));
        }
    }

    private static ResultSet privileges(Connection connection, String catalog,
            String schemaPattern, String tableNamePattern) throws SQLException {
        return connection.getMetaData().getTablePrivileges(catalog, schemaPattern,
                tableNamePattern);
    }
}