package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGResultSetMetaData;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class RsmdBaseNamesTest {
    @BeforeAll
    static void createTable(TestDatabase db) throws SQLException {
        try (var connection = db.connect(); var statement = connection.createStatement()) {
            statement.executeUpdate("""
                    CREATE TABLE m(id serial PRIMARY KEY, g int GENERATED ALWAYS AS IDENTITY,
                                   n text NOT NULL, d int DEFAULT 5, b bigserial, s smallserial)
                    """);
        }
    }

    @Test
    void baseNames(TestDatabase db) throws SQLException {
        try (var connection = db.connect()) {
            var metadata = metadata(connection, "SELECT id AS x FROM m AS z");
            assertTrue(metadata.isWrapperFor(PGResultSetMetaData.class));
            var base = metadata.unwrap(PGResultSetMetaData.class);
            assertSame(metadata, base);
            assertEquals("x", metadata.getColumnLabel(1));
            assertEquals("x", metadata.getColumnName(1));
            assertEquals("", metadata.getSchemaName(1));
            assertEquals("id", base.getBaseColumnName(1));
            assertEquals("m", base.getBaseTableName(1));
            assertEquals("public", base.getBaseSchemaName(1));
            assertEquals(0, base.getFormat(1));
            assertSqlState(PSQLException.class, "22023", () -> base.getFormat(0));
            assertSqlState(PSQLException.class, "22023", () -> base.getBaseColumnName(2));

            var expression = metadata(connection, "SELECT id + 1 FROM m")
                    .unwrap(PGResultSetMetaData.class);
            assertEquals("", expression.getBaseColumnName(1));
            assertEquals("", expression.getBaseTableName(1));
            assertEquals("", expression.getBaseSchemaName(1));
            assertEquals(0, expression.getFormat(1));
        }
    }

    @Test
    void cache(TestDatabase db) throws SQLException {
        var connection = (PgConnection) db.connect();
        ResultSetMetaData second;
        Map<Long, ColumnInfo> filled;
        try (connection) {
            var first = metadata(connection, "SELECT id FROM m").unwrap(PGResultSetMetaData.class);
            second = metadata(connection, "SELECT n AS label FROM m");
            assertTrue(cachedColumns(connection).isEmpty());
            assertEquals("id", first.getBaseColumnName(1));
            filled = cachedColumns(connection);
            assertEquals(7, filled.size());
            assertEquals(1L, filled.keySet().stream().filter(key -> (key & 0xffffL) == 0).count());
            assertEquals(Set.of("id", "g", "n", "d", "b", "s"), filled.entrySet().stream()
                    .filter(entry -> (entry.getKey() & 0xffffL) != 0)
                    .map(entry -> entry.getValue().column).collect(Collectors.toSet()));
        }

        // n was not projected in the first lookup. The closed connection cannot query it.
        assertEquals("n", second.unwrap(PGResultSetMetaData.class).getBaseColumnName(1));
        assertEquals("m", second.getTableName(1));
        assertEquals(ResultSetMetaData.columnNoNulls, second.isNullable(1));
        assertEquals(filled, cachedColumns(connection));
    }

    @Test
    void missingOriginsStayCached(TestDatabase db) throws SQLException {
        PGResultSetMetaData droppedColumn;
        PGResultSetMetaData droppedTable;
        try (var connection = db.connect(); var ddl = connection.createStatement()) {
            ddl.executeUpdate("CREATE TABLE rsmd_missing_column(kept int, gone int)");
            ddl.executeUpdate("CREATE TABLE rsmd_missing_table(gone int)");
            droppedColumn = metadata(connection, "SELECT gone FROM rsmd_missing_column")
                    .unwrap(PGResultSetMetaData.class);
            droppedTable = metadata(connection, "SELECT gone FROM rsmd_missing_table")
                    .unwrap(PGResultSetMetaData.class);

            ddl.executeUpdate("ALTER TABLE rsmd_missing_column DROP COLUMN gone");
            ddl.executeUpdate("DROP TABLE rsmd_missing_table");
            assertEquals("", droppedColumn.getBaseColumnName(1), "dropped column");
            assertEquals("", droppedTable.getBaseColumnName(1), "dropped table");
        }

        // A catalog reload would throw 08003 instead of returning the cached miss.
        assertAll(
                () -> assertEquals("", droppedColumn.getBaseColumnName(1), "dropped column"),
                () -> assertEquals("", droppedTable.getBaseColumnName(1), "dropped table"));
    }

    private static ResultSetMetaData metadata(Connection connection, String sql)
            throws SQLException {
        try (var statement = connection.createStatement(); var rows = statement.executeQuery(sql)) {
            return rows.getMetaData();
        }
    }

    private static Map<Long, ColumnInfo> cachedColumns(PgConnection connection) {
        connection.lock.lock();
        try {
            return Map.copyOf(connection.columnInfo);
        } finally {
            connection.lock.unlock();
        }
    }
}
