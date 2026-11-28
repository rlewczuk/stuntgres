package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Types;
import java.util.Properties;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.JdbcAsserts;
import org.stuntgres.testing.MetaFixture;
import org.stuntgres.testing.MetaRows;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** Compares the UDT and client-info metadata with the shared expectation sections. */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdUdtTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/udt.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void all(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect();
                ResultSet rows = connection.getMetaData()
                        .getUDTs(null, "md1", "%", null)) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "md1", rows);
        }
    }

    @Test
    void types(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db);
            try (ResultSet structs = metadata.getUDTs(null, "md1", "%",
                    new int[] {Types.STRUCT})) {
                rows.assertSection(EXPECTATIONS, "struct", structs);
            }
            try (ResultSet distinct = metadata.getUDTs(null, "md1", "%",
                    new int[] {Types.DISTINCT})) {
                rows.assertSection(EXPECTATIONS, "distinct", distinct);
            }
            try (ResultSet other = metadata.getUDTs(null, "md1", "%",
                    new int[] {Types.JAVA_OBJECT})) {
                rows.assertSection(EXPECTATIONS, "noTypes", other);
            }
            try (ResultSet empty = metadata.getUDTs(null, "md1", "%", new int[0])) {
                rows.assertSection(EXPECTATIONS, "noTypes", empty);
            }
        }
    }

    @Test
    void qualifiedPattern(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db);
            try (ResultSet qualified = metadata.getUDTs(null, null, "md1.pair", null)) {
                rows.assertSection(EXPECTATIONS, "qualified", qualified);
            }
            try (ResultSet prefix = metadata.getUDTs(null, null, "md1.p%", null)) {
                rows.assertSection(EXPECTATIONS, "prefix", prefix);
            }
            try (ResultSet ignored = metadata.getUDTs(null, null, "ignored.md1.pair",
                    null)) {
                rows.assertSection(EXPECTATIONS, "qualified", ignored);
            }
        }
    }

    @Test
    void clientInfo(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            try (ResultSet rows = metadata.getClientInfoProperties()) {
                MetaRows.of(db).maskColumn("DESCRIPTION")
                        .assertSection(EXPECTATIONS, "clientInfo", rows);
            }
            try (ResultSet rows = metadata.getClientInfoProperties()) {
                assertTrue(rows.next(), "one client info row");
                String description = rows.getString("DESCRIPTION");
                assertNotNull(description, "DESCRIPTION");
                assertFalse(description.isEmpty(), "DESCRIPTION");
                assertFalse(rows.next(), "one client info row");
            }
        }
    }

    @Test
    void hideUnprivileged(TestDatabase db) throws SQLException, IOException {
        Properties extra = new Properties();
        extra.setProperty("hideUnprivilegedObjects", "true");
        try (Connection connection = db.connect(extra)) {
            JdbcAsserts.update(connection, "SET ROLE md_reader");
            try (ResultSet rows = connection.getMetaData()
                    .getUDTs(null, "md1", "%", null)) {
                MetaRows.of(db).assertSection(EXPECTATIONS, "hideUnprivileged", rows);
            }
        }
    }

    @Test
    void emptyCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db);
            try (ResultSet empty = metadata.getUDTs("", "md1", "%", null)) {
                rows.assertSection(EXPECTATIONS, "emptyCatalog", empty);
            }
            try (ResultSet own = metadata.getUDTs(db.name(), "md1", "%", null)) {
                rows.assertSection(EXPECTATIONS, "md1", own);
            }
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            SQLException udtFailure = assertSqlState("25P02",
                    () -> metadata.getUDTs(null, "md1", "%", null));
            assertEquals("PSQLException", udtFailure.getClass().getSimpleName(), "getUDTs");
            SQLException clientFailure = assertSqlState("25P02",
                    metadata::getClientInfoProperties);
            assertEquals("PSQLException", clientFailure.getClass().getSimpleName(),
                    "getClientInfoProperties");
            connection.rollback();
            try (ResultSet rows = metadata.getUDTs(null, "md1", "%", null)) {
                MetaRows.of(db).assertSection(EXPECTATIONS, "md1", rows);
            }
        }
    }
}