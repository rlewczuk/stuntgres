package org.stuntgres.jdbc;

import static java.sql.ResultSetMetaData.columnNoNulls;
import static java.sql.ResultSetMetaData.columnNullable;
import static java.sql.ResultSetMetaData.columnNullableUnknown;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class RsmdCatalogTest {
    @BeforeAll
    static void createObjects(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement()) {
            statement.executeUpdate("""
                    CREATE TABLE m(id serial PRIMARY KEY, g int GENERATED ALWAYS AS IDENTITY,
                                   n text NOT NULL, d int DEFAULT 5, b bigserial, s smallserial)
                    """);
            statement.executeUpdate("CREATE VIEW mv AS SELECT id, n FROM m");
        }
    }

    @Test
    void nullability(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement()) {
            var metadata = metadata(statement, "SELECT id, g, n, d FROM m");
            assertEquals(columnNoNulls, metadata.isNullable(1));
            assertEquals(columnNoNulls, metadata.isNullable(2));
            assertEquals(columnNoNulls, metadata.isNullable(3));
            assertEquals(columnNullable, metadata.isNullable(4));
        }
    }

    @Test
    void autoIncrement(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement()) {
            var metadata = metadata(statement, "SELECT id, g, n, d, b, s FROM m");
            assertTrue(metadata.isAutoIncrement(1));
            assertTrue(metadata.isAutoIncrement(2));
            assertFalse(metadata.isAutoIncrement(3));
            assertFalse(metadata.isAutoIncrement(4));
            assertTrue(metadata.isAutoIncrement(5));
            assertTrue(metadata.isAutoIncrement(6));
        }
    }

    @Test
    void serialNames(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement()) {
            var metadata = metadata(statement, "SELECT id, g, b, s FROM m");
            assertEquals("serial", metadata.getColumnTypeName(1));
            assertEquals("serial", metadata.getColumnTypeName(2));
            assertEquals("bigserial", metadata.getColumnTypeName(3));
            assertEquals("smallserial", metadata.getColumnTypeName(4));
        }
    }

    @Test
    void tableName(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement()) {
            var metadata = metadata(statement, "SELECT * FROM m");
            assertEquals(6, metadata.getColumnCount());
            for (int column = 1; column <= 6; column++) {
                assertEquals("m", metadata.getTableName(column));
            }
            assertEquals("m", metadata(statement, "SELECT id AS x FROM m AS z").getTableName(1));
        }
    }

    @Test
    void expression(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement()) {
            var metadata = metadata(statement, "SELECT 1, id + 1 FROM m");
            for (int column = 1; column <= 2; column++) {
                assertEquals("", metadata.getTableName(column));
                assertEquals(columnNullableUnknown, metadata.isNullable(column));
                assertFalse(metadata.isAutoIncrement(column));
            }
        }
    }

    @Test
    void view(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement()) {
            var metadata = metadata(statement, "SELECT * FROM mv");
            for (int column = 1; column <= 2; column++) {
                assertEquals("mv", metadata.getTableName(column));
                assertEquals(columnNullable, metadata.isNullable(column));
                assertFalse(metadata.isAutoIncrement(column));
            }
        }
    }

    private static ResultSetMetaData metadata(Statement statement, String sql) throws SQLException {
        try (var rows = statement.executeQuery(sql)) {
            return rows.getMetaData();
        }
    }
}
