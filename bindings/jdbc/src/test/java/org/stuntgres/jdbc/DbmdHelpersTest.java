package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;

import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Types;
import java.util.List;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGProperty;
import org.stuntgres.core.Oid;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class DbmdHelpersTest {
    @Test
    void queryBindsStrings(TestDatabase db) throws SQLException {
        withMetadata(db, (connection, metadata) -> {
            DbmdQueries core = metadata.queries;
            try (ResultSet rows = core.query("SELECT ?::text AS a, ?::text AS b", "x", null)) {
                assertTrue(rows.next());
                assertEquals("x", rows.getString(1));
                assertNull(rows.getString(2));
                assertTrue(rows.wasNull());
                assertEquals(ResultSet.TYPE_SCROLL_INSENSITIVE, rows.getType());
                assertEquals(ResultSet.CONCUR_READ_ONLY, rows.getConcurrency());
                assertTrue(rows.absolute(1));
                assertEquals("x", rows.getString(1));
                assertFalse(rows.next());
            }
        });
    }

    @Test
    void queryClosesStatement(TestDatabase db) throws SQLException {
        withMetadata(db, (connection, metadata) -> {
            DbmdQueries core = metadata.queries;
            ResultSet rows = core.query("SELECT 1 AS one");
            Statement statement = rows.getStatement();
            assertNotNull(statement);
            assertTrue(statement.isCloseOnCompletion());
            assertFalse(statement.isClosed());
            try {
                assertTrue(rows.next());
                assertEquals(1, rows.getInt(1));
            } finally {
                rows.close();
            }
            assertTrue(statement.isClosed());
        });
    }

    @Test
    void queryFailureClosesStatement(TestDatabase db) throws SQLException {
        withMetadata(db, (connection, metadata) -> {
            DbmdQueries core = metadata.queries;
            // The failed statement object never becomes reachable: query throws instead
            // of returning a result set, so its closure is enforced by query's catch
            // path and is observable only through the intact connection and the next
            // successful query.
            assertSqlState("42601", () -> core.query("SELECT 1 FROM"));
            try (ResultSet rows = core.query("SELECT 1 AS one")) {
                assertTrue(rows.next());
                assertEquals(1, rows.getInt(1));
            }
        });
    }

    @Test
    void memory(TestDatabase db) throws SQLException {
        withMetadata(db, (connection, metadata) -> {
            DbmdQueries core = metadata.queries;
            List<String[]> data = List.of(
                    new String[] {"a", "7"},
                    new String[] {null, null});
            try (ResultSet rows = core.memory(new String[] {"A", "B"},
                    new int[] {Oid.VARCHAR, Oid.INT4}, data)) {
                ResultSetMetaData columns = rows.getMetaData();
                assertEquals("A", columns.getColumnLabel(1));
                assertEquals("B", columns.getColumnLabel(2));
                assertEquals(Types.VARCHAR, columns.getColumnType(1));
                assertEquals(Types.INTEGER, columns.getColumnType(2));
                assertEquals(ResultSet.TYPE_SCROLL_INSENSITIVE, rows.getType());
                assertEquals(ResultSet.CONCUR_READ_ONLY, rows.getConcurrency());
                assertNull(rows.getStatement());
                assertTrue(rows.next());
                assertEquals("a", rows.getString(1));
                assertEquals(7, rows.getInt(2));
                assertFalse(rows.wasNull());
                assertTrue(rows.next());
                assertNull(rows.getString(1));
                assertTrue(rows.wasNull());
                assertEquals(0, rows.getInt(2));
                assertTrue(rows.wasNull());
                assertFalse(rows.next());
            }
        });
    }

    @Test
    void otherCatalog(TestDatabase db) throws SQLException {
        withMetadata(db, (connection, metadata) -> {
            DbmdQueries core = metadata.queries;
            String database = queryString(connection, "SELECT pg_catalog.current_database()");
            assertNotNull(database);
            assertFalse(core.otherCatalog(null));
            assertFalse(core.otherCatalog(database));
            assertTrue(core.otherCatalog(""));
            assertTrue(core.otherCatalog("some_other_database"));
        });
    }

    @Test
    void hideUnprivileged(TestDatabase db) throws SQLException {
        // No lock: the answer is a final field read once by the constructor.
        try (PgConnection connection = (PgConnection) db.connect()) {
            DbmdQueries metadata = ((PgDatabaseMetaData) connection.getMetaData()).queries;
            assertFalse(metadata.hideUnprivileged());
        }
        Properties extra = new Properties();
        extra.setProperty(PGProperty.HIDE_UNPRIVILEGED_OBJECTS.getName(), "true");
        try (PgConnection connection = (PgConnection) db.connect(extra)) {
            DbmdQueries metadata = ((PgDatabaseMetaData) connection.getMetaData()).queries;
            assertTrue(metadata.hideUnprivileged());
        }
    }

    @Test
    void limitsKeptInFailedTransaction(TestDatabase db) throws SQLException {
        withMetadata(db, (connection, metadata) -> {
            DbmdQueries core = metadata.queries;
            assertEquals(63, core.maxNameLength());
            assertEquals(32, core.maxIndexKeys());
            connection.setAutoCommit(false);
            try {
                assertSqlState("22012", () -> {
                    try (Statement statement = connection.createStatement()) {
                        statement.execute("SELECT 1/0");
                    }
                });
                // The transaction is failed now: a new statement would raise 25P02, so
                // both answers prove the kept numbers were returned without any SQL.
                assertEquals(63, core.maxNameLength());
                assertEquals(32, core.maxIndexKeys());
            } finally {
                connection.rollback();
            }
        });
    }

    private static void withMetadata(TestDatabase db, OnMetadata action) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                action.run(connection, (PgDatabaseMetaData) connection.getMetaData());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @FunctionalInterface
    private interface OnMetadata {
        void run(PgConnection connection, PgDatabaseMetaData metadata) throws SQLException;
    }
}