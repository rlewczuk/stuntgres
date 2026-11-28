package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;

import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class DbmdIdentityTest {
    @Test
    void product(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertEquals("PostgreSQL", metadata.getDatabaseProductName());
            // The provider's answer is the session's own server_version text.
            assertEquals(queryString(connection, "SHOW server_version"),
                    metadata.getDatabaseProductVersion());
        }
    }

    @Test
    void databaseVersion(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            int serverVersion = Integer.parseInt(
                    queryString(connection, "SHOW server_version_num"));
            assertEquals(18, metadata.getDatabaseMajorVersion());
            assertEquals(serverVersion % 10000, metadata.getDatabaseMinorVersion());
        }
    }

    @Test
    void jdbcVersion(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertEquals(4, metadata.getJDBCMajorVersion());
            assertEquals(2, metadata.getJDBCMinorVersion());
        }
    }

    @Test
    void userName(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertEquals(db.user(), connection.getMetaData().getUserName());
        }
    }

    @Test
    void readOnly(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertFalse(metadata.isReadOnly());
            connection.setReadOnly(true);
            assertTrue(metadata.isReadOnly());
        }
    }

    @Test
    void connection(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertSame(connection, connection.getMetaData().getConnection());
        }
    }

    @Test
    void wrapper(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertTrue(metadata.isWrapperFor(DatabaseMetaData.class));
            assertSame(metadata, metadata.unwrap(DatabaseMetaData.class));
            assertFalse(metadata.isWrapperFor(String.class));
            // Reference mode establishes the exact class and the null SQLState only.
            assertSqlState(SQLException.class, null, () -> metadata.unwrap(String.class));
        }
    }
}