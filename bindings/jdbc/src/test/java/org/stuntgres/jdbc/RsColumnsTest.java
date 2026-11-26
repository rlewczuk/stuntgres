package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class RsColumnsTest {
    @Test
    void findColumnExact(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 1 AS a, 2 AS b")) {
            assertEquals(1, rows.findColumn("a"));
            assertEquals(2, rows.findColumn("b"));
            assertTrue(rows.next());
            assertFalse(rows.next());
            assertEquals(2, rows.findColumn("b"));
        }
    }

    @Test
    void findColumnCase(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 1 AS \"MiXed\"")) {
            assertEquals(1, rows.findColumn("MiXed"));
            assertEquals(1, rows.findColumn("mixed"));
            assertEquals(1, rows.findColumn("MIXED"));
        }
    }

    @Test
    void findColumnDuplicate(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 1 AS a, 2 AS a")) {
            assertEquals(1, rows.findColumn("a"));
        }
    }

    @Test
    void findColumnMissing(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 1 AS a WHERE false")) {
            assertColumnError("42703", () -> rows.findColumn("absent"));
            assertEquals(1, rows.findColumn("a"));
        }
    }

    @Test
    void findColumnQuotedPair(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 1 AS \"a\", 2 AS \"A\"")) {
            assertEquals(1, rows.findColumn("a"));
            assertEquals(1, rows.findColumn("A"));
        }
    }

    @Test
    void disableColumnSanitiser(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("disableColumnSanitiser", "true");
        try (Connection conn = db.connect(properties); Statement stmt = conn.createStatement()) {
            try (ResultSet rows = stmt.executeQuery("SELECT 1 AS \"MiXed\"")) {
                assertEquals(1, rows.findColumn("MiXed"));
                assertColumnError("42703", () -> rows.findColumn("mixed"));
                assertColumnError("42703", () -> rows.findColumn("MIXED"));
            }
            try (ResultSet rows = stmt.executeQuery("SELECT 1 AS \"a\", 2 AS \"A\"")) {
                assertEquals(1, rows.findColumn("a"));
                assertEquals(2, rows.findColumn("A"));
            }
            try (ResultSet rows = stmt.executeQuery("SELECT 1 AS \"UPPER_ONLY\"")) {
                assertEquals(1, rows.findColumn("Upper_Only"));
            }
        }
    }

    @Test
    void wasNullAfterClose(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            ResultSet rows = stmt.executeQuery("SELECT NULL::int4");
            try (rows) {
                assertFalse(rows.wasNull());
                rows.close();
                assertColumnError("55000", rows::wasNull);
            }
        }
    }

    @Test
    void findColumnAfterClose(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            ResultSet rows = stmt.executeQuery("SELECT 1 AS found");
            try (rows) {
                assertEquals(1, rows.findColumn("found"));
                rows.close();
                assertColumnError("55000", () -> rows.findColumn("found"));
                assertColumnError("55000", () -> rows.findColumn("absent"));
                assertColumnError("55000", () -> rows.findColumn(null));
            }
        }
    }

    private static void assertColumnError(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}
