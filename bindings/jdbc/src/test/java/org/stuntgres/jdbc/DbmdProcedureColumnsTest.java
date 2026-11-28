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

/** Compares {@code getProcedureColumns} with the shared expectation sections. */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdProcedureColumnsTest {
    private static final String EXPECTATIONS =
            "/org/stuntgres/jdbc/dbmd/procedurecolumns.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void md1(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            section(db, "md1", columns(connection, null, "md1", "%", "%"));
        }
    }

    @Test
    void oneRoutine(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            section(db, "oneRoutine", columns(connection, null, "md1", "p\\_inout", "%"));
        }
    }

    @Test
    void columnPattern(TestDatabase db) throws SQLException, IOException {
        // pgjdbc 42.7.13 accepts columnNamePattern and ignores it, as this class does:
        // a documented deviation from design 5.1 rule 2 and the part wording. All three
        // f_scalar rows come back; no client-side filter is applied.
        try (Connection connection = db.connect()) {
            section(db, "columnPattern",
                    columns(connection, null, "md1", "f\\_scalar", "b"));
        }
    }

    @Test
    void quotedNames(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            section(db, "quotedNames", columns(connection, null, "Md2", "F Mixed", null));
        }
    }

    @Test
    void emptyCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            assertAll(
                    () -> section(db, "emptyCatalog",
                            columns(connection, "", "md1", "%", "%")),
                    () -> section(db, "md1",
                            columns(connection, db.name(), "md1", "%", "%")));
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            connection.getCatalog();                 // warm the lazy catalog before the failure
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            SQLException failure = assertSqlState("25P02",
                    () -> metadata.getProcedureColumns(null, "md1", "%", "%"));
            assertEquals("PSQLException", failure.getClass().getSimpleName(),
                    "getProcedureColumns");
            rows(db).assertSection(EXPECTATIONS, "emptyCatalog",
                    metadata.getProcedureColumns("", "md1", "%", "%"));
            connection.rollback();
            rows(db).assertSection(EXPECTATIONS, "md1",
                    metadata.getProcedureColumns(null, "md1", "%", "%"));
        }
    }

    private static MetaRows rows(TestDatabase db) {
        return MetaRows.of(db).mask("_\\d+$", "_<oid>");
    }

    private static ResultSet columns(Connection connection, String catalog, String schema,
            String procedure, String column) throws SQLException {
        return connection.getMetaData().getProcedureColumns(catalog, schema, procedure, column);
    }

    private static void section(TestDatabase db, String name, ResultSet found)
            throws SQLException, IOException {
        try (found) {
            rows(db).assertSection(EXPECTATIONS, name, found);
        }
    }
}