package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.MetaFixture;
import org.stuntgres.testing.MetaRows;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/** Compares {@code getColumnPrivileges} with the shared expectation sections. */
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class DbmdColumnPrivilegesTest {
    private static final String EXPECTATIONS =
            "/org/stuntgres/jdbc/dbmd/columnprivileges.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void child(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "child",
                    privileges(connection, null, "md1", "child", "%"));
        }
    }

    @Test
    void parent(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "parent",
                    privileges(connection, null, "md1", "parent", null));
        }
    }

    @Test
    void columnPattern(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "columnPattern",
                    privileges(connection, null, "md1", "child", "amount"));
        }
    }

    @Test
    void ownCatalog(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, "child",
                    privileges(connection, db.name(), "md1", "child", "%"));
        }
    }

    @Test
    void emptyResults(TestDatabase db) throws SQLException, IOException {
        try (Connection connection = db.connect()) {
            assertAll(
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "empty",
                            privileges(connection, "", "md1", "child", "%")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "empty",
                            privileges(connection, null, "md1", "chil_", "%")),
                    () -> MetaRows.of(db).assertSection(EXPECTATIONS, "empty",
                            privileges(connection, null, "md1", "child", "")));
        }
    }

    @Test
    void privilegeOrder(TestDatabase db) throws SQLException {
        List<String> privileges = new ArrayList<>();
        try (Connection connection = db.connect();
                ResultSet rows = privileges(connection, null, "md1", "parent", "code")) {
            while (rows.next()) {
                privileges.add(rows.getString("PRIVILEGE"));
            }
        }
        assertEquals(List.of("DELETE", "INSERT", "REFERENCES", "SELECT", "TRIGGER",
                "TRUNCATE", "UNKNOWN", "UPDATE"), privileges, "md1.parent.code privileges");
    }

    @Test
    void failedTransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            DatabaseMetaData metadata = connection.getMetaData();
            connection.getCatalog();
            connection.setAutoCommit(false);
            assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
            SQLException failure = assertSqlState("25P02",
                    () -> metadata.getColumnPrivileges(null, "md1", "child", "%"));
            assertEquals("PSQLException", failure.getClass().getSimpleName(),
                    "getColumnPrivileges");
            try (ResultSet empty = metadata.getColumnPrivileges("", "md1", "child", "%")) {
                assertFalse(empty.next(), "empty catalog row");
            }
            connection.rollback();
            assertEquals(49,
                    countRows(metadata.getColumnPrivileges(null, "md1", "child", "%")),
                    "md1.child privileges after rollback");
        }
    }

    private static ResultSet privileges(Connection connection, String catalog, String schema,
            String table, String column) throws SQLException {
        return connection.getMetaData().getColumnPrivileges(catalog, schema, table, column);
    }

    private static int countRows(ResultSet rows) throws SQLException {
        try (rows) {
            int count = 0;
            while (rows.next()) {
                count++;
            }
            return count;
        }
    }
}