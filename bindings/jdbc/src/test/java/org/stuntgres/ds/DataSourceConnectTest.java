package org.stuntgres.ds;

import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.Connection;
import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class DataSourceConnectTest {
    @Test
    void getConnection(TestDatabase db) throws SQLException {
        PGSimpleDataSource source = new PGSimpleDataSource();
        source.setUrl(db.jdbcUrl());
        source.setUser(db.user());
        source.setPassword(db.password());
        Connection connection = source.getConnection();
        try (connection) {
            assertFalse(connection.isClosed());
        }
        assertTrue(connection.isClosed());
    }

    @Test
    void getConnectionWithCredentials(TestDatabase db) throws SQLException {
        PGSimpleDataSource source = new PGSimpleDataSource();
        source.setUrl(db.jdbcUrl());
        assertCredentialsUnset(source);
        Connection connection = source.getConnection(db.user(), db.password());
        try (connection) {
            assertFalse(connection.isClosed());
            assertCredentialsUnset(source);
        }
        assertTrue(connection.isClosed());
    }

    private static void assertCredentialsUnset(PGSimpleDataSource source) {
        assertTrue(source.getUser() == null, "Bean user must stay unset");
        assertTrue(source.getPassword() == null, "Bean password must stay unset");
    }
}
