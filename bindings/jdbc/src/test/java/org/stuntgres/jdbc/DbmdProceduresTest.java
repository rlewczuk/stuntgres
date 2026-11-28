package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.io.IOException;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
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

/** Compares {@code getProcedures} with the shared expectation sections. */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdProceduresTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/procedures.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void md1(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            masked(db).assertSection(EXPECTATIONS, "md1",
                    procedures(connection, null, "md1", "%"));
        }
    }

    @Test
    void specificName(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            String specific;
            try (ResultSet rows = procedures(connection, null, "md1", "p_simple")) {
                assertTrue(rows.next(), "p_simple row");
                assertEquals("p_simple", rows.getString("PROCEDURE_NAME"), "PROCEDURE_NAME");
                specific = rows.getString("SPECIFIC_NAME");
                assertFalse(rows.next(), "second procedure row");
            }
            String oid = queryString(connection, "SELECT 'md1.p_simple'::regproc::oid");
            assertEquals("p_simple_" + oid, specific, "SPECIFIC_NAME");
        }
    }

    @Test
    void patterns(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows rows = masked(db);
            assertAll(
                    () -> rows.assertSection(EXPECTATIONS, "patternsEscaped",
                            procedures(connection, null, "md1", "p\\_s%")),
                    () -> rows.assertSection(EXPECTATIONS, "patternsFunctions",
                            procedures(connection, null, "md1", "f%")));
        }
    }

    @Test
    void schemaAndNullPatterns(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows rows = masked(db).keep("PROCEDURE_SCHEM", "md1", "Md2");
            assertAll(
                    () -> rows.assertSection(EXPECTATIONS, "md1",
                            procedures(connection, null, "md%", null)),
                    () -> rows.assertSection(EXPECTATIONS, "md1",
                            procedures(connection, null, null, null)),
                    () -> masked(db).assertSection(EXPECTATIONS, "patternsFunctions",
                            procedures(connection, null, "md1", "")),
                    () -> masked(db).assertSection(EXPECTATIONS, "patternsFunctions",
                            procedures(connection, null, "Md2", null)));
        }
    }

    @Test
    void hideUnprivileged(TestDatabase db) throws SQLException, IOException {
        Properties extra = new Properties();
        extra.setProperty("hideUnprivilegedObjects", "true");
        try (Connection connection = db.connect(extra)) {
            update(connection, "SET ROLE md_reader");
            masked(db).assertSection(EXPECTATIONS, "hideUnprivileged",
                    procedures(connection, null, "md1", "%"));
        }
    }

    @Test
    void emptyCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "emptyCatalog",
                            metadata.getProcedures("", "md1", "%")),
                    () -> masked(db).assertSection(EXPECTATIONS, "md1",
                            metadata.getProcedures(db.name(), "md1", "%")));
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
                    () -> metadata.getProcedures(null, "md1", "%"));
            assertEquals("PSQLException", failure.getClass().getSimpleName(), "getProcedures");
            MetaRows.of(db).assertSection(EXPECTATIONS, "emptyCatalog",
                    metadata.getProcedures("", "md1", "%"));
            connection.rollback();
            masked(db).assertSection(EXPECTATIONS, "md1",
                    metadata.getProcedures(null, "md1", "%"));
        }
    }

    private static ResultSet procedures(Connection connection, String catalog,
            String schemaPattern, String procedureNamePattern) throws SQLException {
        return connection.getMetaData().getProcedures(catalog, schemaPattern,
                procedureNamePattern);
    }

    private static MetaRows masked(TestDatabase db) {
        return MetaRows.of(db).mask("_[0-9]+$", "_<oid>");
    }
}