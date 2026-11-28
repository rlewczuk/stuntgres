package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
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

/** Compares {@code getFunctions} with the shared expectation sections. */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdFunctionsTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/functions.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void md1(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).mask("_\\d+$", "_<oid>").assertSection(EXPECTATIONS, "md1",
                    connection.getMetaData().getFunctions(null, "md1", "%"));
        }
    }

    @Test
    void quoted(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).mask("_\\d+$", "_<oid>").assertSection(EXPECTATIONS,
                    "quoted", connection.getMetaData().getFunctions(null, "Md2", null));
        }
    }

    @Test
    void patterns(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            MetaRows rows = MetaRows.of(db).mask("_\\d+$", "_<oid>");
            rows.assertSection(EXPECTATIONS, "patterns",
                    metadata.getFunctions(null, "md1", "f\\_s%"));
            rows.assertSection(EXPECTATIONS, "emptyPattern",
                    metadata.getFunctions(null, "md1", ""));
        }
    }

    @Test
    void hideUnprivileged(TestDatabase db) throws SQLException, IOException {
        Properties extra = new Properties();
        extra.setProperty("hideUnprivilegedObjects", "true");
        try (Connection connection = db.connect(extra)) {
            JdbcAsserts.update(connection, "SET ROLE md_reader");
            MetaRows.of(db).mask("_\\d+$", "_<oid>").assertSection(EXPECTATIONS,
                    "hideUnprivileged",
                    connection.getMetaData().getFunctions(null, "md1", "%"));
        }
    }

    @Test
    void emptyCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            try (ResultSet empty = metadata.getFunctions("", "md1", "%")) {
                // pgjdbc declares seven fields and leaves position 4 unassigned
                // (PgDatabaseMetaData.java:3271-3279); the reference cannot answer that
                // position, so the other six are compared here.
                ResultSetMetaData shape = empty.getMetaData();
                assertEquals(7, shape.getColumnCount());
                assertFalse(empty.next());
                assertEquals("FUNCTION_CAT", shape.getColumnLabel(1));
                assertEquals(Types.VARCHAR, shape.getColumnType(1));
                assertEquals("FUNCTION_SCHEM", shape.getColumnLabel(2));
                assertEquals(Types.VARCHAR, shape.getColumnType(2));
                assertEquals("FUNCTION_NAME", shape.getColumnLabel(3));
                assertEquals(Types.VARCHAR, shape.getColumnType(3));
                assertEquals("FUNCTION_TYPE", shape.getColumnLabel(5));
                assertEquals(Types.SMALLINT, shape.getColumnType(5));
                assertEquals("REMARKS", shape.getColumnLabel(6));
                assertEquals(Types.VARCHAR, shape.getColumnType(6));
                assertEquals("SPECIFIC_NAME", shape.getColumnLabel(7));
                assertEquals(Types.VARCHAR, shape.getColumnType(7));
            }
            MetaRows.of(db).mask("_\\d+$", "_<oid>").assertSection(EXPECTATIONS, "md1",
                    metadata.getFunctions(db.name(), "md1", "%"));
        }
    }

    @Test
    @Modes({Mode.REFERENCE})
    void emptyCatalogReference(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                ResultSet empty = connection.getMetaData().getFunctions("", "md1", "%")) {
            assertEquals(7, empty.getMetaData().getColumnCount());
            assertFalse(empty.next());
            // The reference leaves the fourth field null; naming it throws.
            assertThrows(NullPointerException.class,
                    () -> empty.getMetaData().getColumnLabel(4));
        }
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            // Resolve the cached catalog first so the foreign answer needs no query.
            connection.getCatalog();
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            SQLException failure = assertSqlState("25P02",
                    () -> metadata.getFunctions(null, "md1", "%"));
            assertEquals("PSQLException", failure.getClass().getSimpleName(), "getFunctions");
            try (ResultSet empty = metadata.getFunctions("", "md1", "%")) {
                assertEquals(7, empty.getMetaData().getColumnCount());
                assertFalse(empty.next());
            }
            connection.rollback();
            MetaRows.of(db).mask("_\\d+$", "_<oid>").assertSection(EXPECTATIONS, "md1",
                    metadata.getFunctions(null, "md1", "%"));
        }
    }
}