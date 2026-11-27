package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.MetaFixture;
import org.stuntgres.testing.MetaRows;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class MetaFixtureTest {
    private static final String EXPECTATIONS = "/org/stuntgres/jdbc/dbmd/fixture.txt";

    @BeforeAll
    static void loadFixture(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void loads(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement();
                ResultSet rows = statement.executeQuery("""
                        SELECT a.attnum, a.attname, a.attisdropped
                        FROM pg_catalog.pg_attribute a
                        JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
                        JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
                        WHERE n.nspname = 'md1' AND c.relname = 'dropcol' AND a.attnum > 0
                        ORDER BY a.attnum
                        """)) {
            assertTrue(rows.next(), "first attribute");
            assertEquals(1, rows.getInt(1));
            assertEquals("a", rows.getString(2));
            assertFalse(rows.getBoolean(3));
            assertFalse(rows.wasNull());

            assertTrue(rows.next(), "dropped middle attribute");
            assertEquals(2, rows.getInt(1));
            assertTrue(rows.getBoolean(3));

            assertTrue(rows.next(), "last attribute");
            assertEquals(3, rows.getInt(1));
            assertEquals("c", rows.getString(2));
            assertFalse(rows.getBoolean(3));
            assertFalse(rows.wasNull());
            assertFalse(rows.next(), "unexpected attribute");
        }
    }

    @Test
    void relations(TestDatabase db) throws SQLException, IOException {
        assertCatalogSection(db, "relations", """
                SELECT n.nspname, c.relkind, c.relname
                FROM pg_catalog.pg_class c
                JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
                WHERE n.nspname IN ('md1', 'Md2')
                  AND c.relkind IN ('r','p','v','m','S','f','i','c')
                ORDER BY 1, 2, 3
                """);
    }

    @Test
    void routines(TestDatabase db) throws SQLException, IOException {
        assertCatalogSection(db, "routines", """
                SELECT n.nspname, p.prokind, p.proname
                FROM pg_catalog.pg_proc p
                JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
                WHERE n.nspname IN ('md1', 'Md2')
                ORDER BY 1, 2, 3
                """);
    }

    @Test
    void constraints(TestDatabase db) throws SQLException, IOException {
        assertCatalogSection(db, "constraints", """
                SELECT c.contype, c.conname
                FROM pg_catalog.pg_constraint c
                JOIN pg_catalog.pg_namespace n ON n.oid = c.connamespace
                WHERE n.nspname IN ('md1', 'Md2')
                ORDER BY 1, 2
                """);
    }

    @Test
    void temp(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            MetaFixture.createTemp(connection);
            try (Statement statement = connection.createStatement();
                    ResultSet rows = statement.executeQuery(
                            "SELECT relname FROM pg_catalog.pg_class WHERE relname = 'md_temp'")) {
                assertTrue(rows.next());
                assertEquals("md_temp", rows.getString(1));
                assertFalse(rows.next());
            }
        }
    }

    private static void assertCatalogSection(TestDatabase db, String section, String query)
            throws SQLException, IOException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            MetaRows.of(db).assertSection(EXPECTATIONS, section, statement.executeQuery(query));
        }
    }
}
