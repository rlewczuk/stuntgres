package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrowsExactly;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.ClientInfoStatus;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLClientInfoException;
import java.sql.SQLException;
import java.sql.SQLWarning;
import java.sql.Statement;
import java.util.HashMap;
import java.util.Map;
import java.util.Properties;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class ConnSettingsTest {
    @Test
    void catalog(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertEquals(db.name(), connection.getCatalog());
            assertEquals(db.name(), connection.getCatalog());
            connection.setCatalog("other");
            assertEquals(db.name(), connection.getCatalog());
        }
    }

    @Test
    void schema(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE SCHEMA conn_settings_schema");
            assertEquals("public", connection.getSchema());
            connection.setSchema("conn_settings_schema");
            assertEquals("conn_settings_schema", connection.getSchema());
            update(connection, "CREATE TABLE conn_settings_schema_table (id int4)");
            assertEquals("1", queryString(connection,
                    "SELECT count(*) FROM pg_catalog.pg_class c "
                            + "JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace "
                            + "WHERE c.relname = 'conn_settings_schema_table' "
                            + "AND n.nspname = 'conn_settings_schema'"));
            connection.setSchema(null);
            assertEquals("public", connection.getSchema());
        }
    }

    @Test
    void schemaWithQuote(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE SCHEMA \"conn'schema\"");
            connection.setSchema("conn'schema");
            assertEquals("conn'schema", connection.getSchema());
        }
    }

    @Test
    void clientInfoDefault(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertNotNull(connection.getClientInfo("ApplicationName"));
            assertNull(connection.getClientInfo("other"));
            assertEquals(Set.of("ApplicationName"),
                    connection.getClientInfo().stringPropertyNames());
        }
    }

    @Test
    void setApplicationName(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setClientInfo("ApplicationName", "it's me");
            assertEquals("it's me", queryString(connection, "SHOW application_name"));
            assertEquals("it's me", connection.getClientInfo("ApplicationName"));
            connection.setClientInfo("ApplicationName", null);
            assertEquals("", queryString(connection, "SHOW application_name"));
            assertEquals("", connection.getClientInfo("ApplicationName"));
        }
    }

    @Test
    void unknownClientInfo(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.clearWarnings();
            connection.setClientInfo("x", "y");
            SQLWarning warning = connection.getWarnings();
            assertNotNull(warning);
            assertEquals("0A000", warning.getSQLState());
            assertNull(connection.getClientInfo("x"));
        }
    }

    @Test
    void clientInfoProperties(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            Properties properties = new Properties();
            properties.setProperty("ApplicationName", "conn settings");
            connection.setClientInfo(properties);
            assertEquals("conn settings", queryString(connection, "SHOW application_name"));
            assertEquals("conn settings", connection.getClientInfo("ApplicationName"));
        }
    }

    @Test
    void clientInfoOnClosedConnection(TestDatabase db) throws SQLException {
        try (Connection resource = db.connect()) {
            Connection connection = resource;
            connection.close();
            SQLClientInfoException failure = assertThrowsExactly(SQLClientInfoException.class,
                    () -> connection.setClientInfo("ApplicationName", "x"));
            assertEquals(Map.of("ApplicationName", ClientInfoStatus.REASON_UNKNOWN),
                    failure.getFailedProperties());
        }

        try (Connection resource = db.connect()) {
            Connection connection = resource;
            connection.close();
            Properties properties = new Properties();
            properties.setProperty("ApplicationName", "x");
            properties.setProperty("x", "y");
            SQLClientInfoException failure = assertThrowsExactly(SQLClientInfoException.class,
                    () -> connection.setClientInfo(properties));
            assertEquals(Map.of("ApplicationName", ClientInfoStatus.REASON_UNKNOWN,
                    "x", ClientInfoStatus.REASON_UNKNOWN), failure.getFailedProperties());
        }
    }

    @Test
    void typeMap(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertTrue(connection.getTypeMap().isEmpty());
            Map<String, Class<?>> types = new HashMap<>();
            types.put("text", String.class);
            connection.setTypeMap(types);
            assertSame(types, connection.getTypeMap());
        }
    }

    @Test
    void holdability(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertEquals(ResultSet.CLOSE_CURSORS_AT_COMMIT, connection.getHoldability());
            try (Statement statement = connection.createStatement()) {
                assertEquals(ResultSet.CLOSE_CURSORS_AT_COMMIT,
                        statement.getResultSetHoldability());
            }
            connection.setHoldability(ResultSet.HOLD_CURSORS_OVER_COMMIT);
            assertEquals(ResultSet.HOLD_CURSORS_OVER_COMMIT, connection.getHoldability());
            try (Statement statement = connection.createStatement()) {
                assertEquals(ResultSet.HOLD_CURSORS_OVER_COMMIT,
                        statement.getResultSetHoldability());
            }
            assertSqlState("22023", () -> connection.setHoldability(9999));
            assertEquals(ResultSet.HOLD_CURSORS_OVER_COMMIT, connection.getHoldability());
        }
    }

    @Test
    void nativeSql(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertEquals("SELECT abs($1), $2",
                    connection.nativeSQL("SELECT {fn abs(?)}, ?"));
            assertEquals("SELECT 1; SELECT $1", connection.nativeSQL("SELECT 1; SELECT ?"));
        }
    }

    @Test
    void closedConnection(TestDatabase db) throws SQLException {
        try (Connection resource = db.connect()) {
            Connection connection = resource;
            connection.close();
            assertSqlState("08003", connection::getSchema);
            assertSqlState("08003", () -> connection.setSchema("other"));
            assertSqlState("08003", connection::getCatalog);
            assertSqlState("08003", connection::getTypeMap);
            assertSqlState("08003", connection::getHoldability);
            assertSqlState("08003", () -> connection.nativeSQL("SELECT 1"));
        }
    }
}