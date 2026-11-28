package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;

import java.io.IOException;
import java.io.InputStream;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.Driver;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class DbmdOwnIdentityTest {
    @Test
    void driverName(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertEquals("stuntgres JDBC Driver", connection.getMetaData().getDriverName());
        }
    }

    @Test
    void driverVersion(TestDatabase db) throws SQLException, IOException {
        Properties properties = new Properties();
        try (InputStream resource = DbmdOwnIdentityTest.class.getResourceAsStream(
                "/org/stuntgres/version.properties")) {
            assertNotNull(resource, "/org/stuntgres/version.properties");
            properties.load(resource);
        }
        String version = properties.getProperty("version");
        assertNotNull(version, "version");
        int majorEnd = version.indexOf('.');
        int minorEnd = version.indexOf('.', majorEnd + 1);
        int major = Integer.parseInt(version, 0, majorEnd, 10);
        int minor = Integer.parseInt(version, majorEnd + 1,
                minorEnd < 0 ? version.length() : minorEnd, 10);
        Driver driver = new Driver();
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertEquals(version, metadata.getDriverVersion());
            assertEquals(major, metadata.getDriverMajorVersion());
            assertEquals(minor, metadata.getDriverMinorVersion());
            assertEquals(driver.getMajorVersion(), metadata.getDriverMajorVersion());
            assertEquals(driver.getMinorVersion(), metadata.getDriverMinorVersion());
        }
    }

    @Test
    void url(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertEquals(db.jdbcUrl(), connection.getMetaData().getURL());
        }
    }
}