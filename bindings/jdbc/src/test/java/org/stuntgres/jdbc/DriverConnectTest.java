package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.Driver;
import java.sql.DriverManager;
import java.sql.SQLException;
import java.util.Properties;
import java.util.ServiceLoader;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.PqException;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class DriverConnectTest {
    @Test
    void connectsThroughDriverManager(TestDatabase db) throws SQLException {
        try (Connection resource = db.connect()) {
            Connection connection = resource;
            assertFalse(connection.isClosed());
            connection.close();
            assertTrue(connection.isClosed());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void serviceLoader() {
        for (Driver driver : ServiceLoader.load(Driver.class)) {
            if (driver.getClass().getName().equals("org.stuntgres.Driver")) {
                return;
            }
        }
        fail("ServiceLoader did not discover org.stuntgres.Driver");
    }

    @Test
    @Modes({Mode.REFERENCE, Mode.ORACLE})
    void unknownDatabase(TestDatabase db) {
        assertConnectFailure("3D000", db.jdbcUrl() + "_absent", credentials(db));
    }

    @Test
    @Modes({Mode.REFERENCE, Mode.ORACLE})
    void wrongPassword(TestDatabase db) {
        Properties info = credentials(db);
        info.setProperty("password", db.password() + "-wrong");
        assertConnectFailure("28P01", db.jdbcUrl(), info);
    }

    @Test
    @Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
    void refusedPort(TestDatabase db) throws SQLException {
        String url = db.jdbcUrl();
        int path = url.lastIndexOf('/');
        int port = url.lastIndexOf(':', path);
        String refusedUrl = url.substring(0, port + 1) + "1" + url.substring(path);
        DriverManager.getDriver(refusedUrl);
        assertConnectFailure("08001", refusedUrl, credentials(db));
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void urlParametersWin(TestDatabase db) throws SQLException, PqException {
        Properties info = credentials(db);
        info.setProperty("ApplicationName", "fromprops");
        try (Connection connection = DriverManager.getConnection(
                db.jdbcUrl() + "?ApplicationName=fromurl", info)) {
            PgConnection pg = (PgConnection) connection;
            pg.lock.lock();
            try {
                assertEquals("fromurl", pg.pq().parameterStatus("application_name"));
            } finally {
                pg.lock.unlock();
            }
        }
    }

    private static Properties credentials(TestDatabase db) {
        Properties info = new Properties();
        info.setProperty("user", db.user());
        info.setProperty("password", db.password());
        return info;
    }

    private static void assertConnectFailure(String state, String url, Properties info) {
        assertSqlState(state, () -> {
            try (Connection connection = DriverManager.getConnection(url, info)) {
                fail("Unexpected connection of type " + connection.getClass().getName());
            }
        });
    }
}
