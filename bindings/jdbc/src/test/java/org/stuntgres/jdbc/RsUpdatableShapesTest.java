package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.jdbc.RsUpdatableTest.updatable;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class RsUpdatableShapesTest {
    @Test
    void twoTables(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = updatable(connection)) {
            update(connection, "CREATE TABLE analysis_left (id integer PRIMARY KEY)",
                    "CREATE TABLE analysis_right (other_id integer PRIMARY KEY)");
            try (ResultSet rows = stmt.executeQuery("""
                    SELECT l.id, r.other_id FROM analysis_left AS l
                    JOIN analysis_right AS r ON l.id = r.other_id
                    """)) {
                // FEATURES 4.1 rejects mixed source OIDs independently of pgjdbc's SQL parser.
                assertSqlState(PSQLException.class, "24000", rows::moveToInsertRow);
            }
        }
    }

    @Test
    void expressionOnly(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = updatable(connection);
                ResultSet rows = stmt.executeQuery("SELECT 1")) {
            assertSqlState(PSQLException.class, "24000", rows::moveToInsertRow);
        }
    }

    @Test
    void view(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = updatable(connection)) {
            update(connection, "CREATE TABLE analysis_view_base (id integer PRIMARY KEY)",
                    "CREATE VIEW analysis_view AS SELECT * FROM analysis_view_base");
            try (ResultSet rows = stmt.executeQuery("SELECT * FROM analysis_view")) {
                assertSqlState(PSQLException.class, "24000", rows::moveToInsertRow);
            }
        }
    }

    @Test
    void nullableUnique(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = updatable(connection)) {
            update(connection, """
                    CREATE TABLE analysis_nullable (a integer NOT NULL, b integer, UNIQUE (a, b))
                    """);
            try (ResultSet rows = stmt.executeQuery("SELECT * FROM analysis_nullable")) {
                assertSqlState(PSQLException.class, "24000", rows::moveToInsertRow);
            }
        }
    }

    @Test
    void analysisOnce(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TABLE analysis_once (id integer PRIMARY KEY)",
                    "INSERT INTO analysis_once VALUES (7)");
            connection.setAutoCommit(false);
            String query = "SELECT * FROM analysis_once";
            try (Statement cachedStmt = updatable(connection);
                    Statement freshStmt = updatable(connection);
                    Statement readOnlyStmt = connection.createStatement();
                    ResultSet cached = cachedStmt.executeQuery(query);
                    ResultSet fresh = freshStmt.executeQuery(query);
                    ResultSet readOnly = readOnlyStmt.executeQuery(query)) {
                cached.moveToInsertRow();
                assertTrue(readOnly.next());
                // A failed transaction closes the catalog path, not the retained results.
                assertSqlState("22012", () -> update(connection, "SELECT 1 / 0"));
                assertSqlState(PSQLException.class, "25P02", fresh::moveToInsertRow);
                assertSqlState(PSQLException.class, "24000", () -> readOnly.updateInt(1, 9));
                cached.updateInt(1, 9);
                connection.rollback();
                fresh.moveToInsertRow();
                assertEquals("7", queryString(connection, query));
            } finally {
                connection.rollback();
            }
        }
    }

    @Test
    void selectedOrigins(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = updatable(connection)) {
            update(connection, "CREATE SCHEMA \"Analysis Schema\"", """
                    CREATE TABLE "Analysis Schema"."Mixed Table" (
                        a integer NOT NULL, b integer NOT NULL, c integer NOT NULL,
                        PRIMARY KEY (b, a), UNIQUE (c))
                    """);
            try (ResultSet primary = stmt.executeQuery("""
                    SELECT a AS alias_a, c, b AS alias_b, 1 AS expression
                    FROM "Analysis Schema"."Mixed Table"
                    """)) {
                primary.moveToInsertRow();
            }
            try (ResultSet secondary = stmt.executeQuery("""
                    SELECT 1 AS a, c FROM "Analysis Schema"."Mixed Table"
                    """)) {
                secondary.moveToInsertRow();
            }
        }
    }

    @Test
    void unusableUniqueIndexes(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect(); Statement stmt = updatable(connection)) {
            update(connection, "CREATE TABLE analysis_index (a integer NOT NULL)",
                    "CREATE UNIQUE INDEX analysis_index_partial ON analysis_index (a) WHERE a > 0",
                    "CREATE UNIQUE INDEX analysis_index_expression ON analysis_index ((-a))");
            try (ResultSet rows = stmt.executeQuery("SELECT * FROM analysis_index")) {
                assertSqlState(PSQLException.class, "24000", rows::moveToInsertRow);
            }
        }
    }
}
