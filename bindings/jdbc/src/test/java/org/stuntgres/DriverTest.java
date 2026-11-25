package org.stuntgres;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.io.InputStream;
import java.sql.DriverManager;
import java.sql.DriverPropertyInfo;
import java.sql.SQLException;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.PqLibrary;
import org.stuntgres.testing.ChildJvm;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

@UnitTest
class DriverTest {
    private static final String URL = "jdbc:stuntgres://h/db";
    private static final String HARNESS_FORM = "jdbc:stuntgres://127.0.0.1:5433/t00001";
    private static final String MALFORMED_URL = "jdbc:stuntgres:/";

    @Test
    void foreignUrlGivesNull() throws SQLException {
        Driver driver = new Driver();
        Properties info = invalidProperties();
        assertNull(driver.connect("jdbc:postgresql://h/db", info));
        assertNull(driver.connect("jdbc:other:x", info));
    }

    @Test
    void nullUrl() {
        Driver driver = new Driver();
        SQLException failure = assertSqlState(SQLException.class, null,
                () -> driver.connect(null, invalidProperties()));
        assertEquals("url is null", failure.getMessage());
        assertThrows(NullPointerException.class, () -> driver.acceptsURL(null));
    }

    @Test
    void unparsableUrl() {
        Driver driver = new Driver();
        PSQLException failure = assertSqlState(PSQLException.class, "99999",
                () -> driver.connect(MALFORMED_URL, new Properties()));
        assertEquals("Unable to parse URL", failure.getMessage());
    }

    @Test
    void nonStringProperty() {
        Driver driver = new Driver();
        Properties info = invalidProperties();
        for (String url : List.of(URL + "?user=fromurl", MALFORMED_URL)) {
            PSQLException failure = assertSqlState(PSQLException.class, "99999",
                    () -> driver.connect(url, info));
            assertEquals("Connection property values must be strings.", failure.getMessage());
        }
    }

    @Test
    void acceptsUrl() {
        Driver driver = new Driver();
        assertTrue(driver.acceptsURL(HARNESS_FORM));
        assertFalse(driver.acceptsURL(MALFORMED_URL));
        assertFalse(driver.acceptsURL("jdbc:postgresql://h/db"));
    }

    @Test
    void propertyInfo() {
        Driver driver = new Driver();
        Properties info = new Properties();
        info.setProperty("user", "fromprops");
        DriverPropertyInfo[] rows = driver.getPropertyInfo(URL + "?user=fromurl", info);
        PGProperty[] properties = PGProperty.values();
        assertEquals(92, rows.length);
        for (int i = 0; i < rows.length; i++) {
            assertEquals(properties[i].getName(), rows[i].name);
        }
        int user = PGProperty.USER.ordinal();
        assertEquals("fromurl", rows[user].value);
        assertEquals("fromprops", driver.getPropertyInfo(MALFORMED_URL, info)[user].value);
        assertEquals("fromprops", info.getProperty("user"));
    }

    @Test
    void versions() throws IOException {
        Driver driver = new Driver();
        Properties metadata = new Properties();
        try (InputStream resource = DriverTest.class.getResourceAsStream("version.properties")) {
            assertNotNull(resource);
            metadata.load(resource);
        }
        String version = metadata.getProperty("version");
        assertNotNull(version);
        String[] components = version.split("\\.");
        assertEquals(Integer.parseInt(components[0]), driver.getMajorVersion());
        assertEquals(Integer.parseInt(components[1]), driver.getMinorVersion());
        if (version.equals("0.1.0")) {
            assertEquals(0, driver.getMajorVersion());
            assertEquals(1, driver.getMinorVersion());
        }
        assertFalse(driver.jdbcCompliant());
        assertEquals("org.stuntgres", driver.getParentLogger().getName());
    }

    @Test
    void registration() throws SQLException {
        assertTrue(Driver.isRegistered());
        java.sql.Driver first = registeredDriver();
        try {
            assertThrows(IllegalStateException.class, Driver::register);
            assertSame(first, registeredDriver());
            Driver.deregister();
            assertFalse(Driver.isRegistered());
            assertTrue(DriverManager.drivers().noneMatch(Driver.class::isInstance));
            assertThrows(IllegalStateException.class, Driver::deregister);
            Driver.register();
            assertTrue(Driver.isRegistered());
            assertNotSame(first, registeredDriver());
        } finally {
            if (!Driver.isRegistered()) {
                Driver.register();
            }
        }
    }

    @Test
    void noNativeCodeAtClassLoad() throws IOException {
        ChildJvm.Outcome child = ChildJvm.run(ColdStart.class, Map.of(), List.of());
        assertEquals(0, child.exitCode(), child::output);
    }

    private static java.sql.Driver registeredDriver() throws SQLException {
        java.sql.Driver driver = DriverManager.getDriver(URL);
        List<java.sql.Driver> registrations = DriverManager.drivers()
                .filter(Driver.class::isInstance).toList();
        assertEquals(1, registrations.size());
        assertSame(registrations.get(0), driver);
        assertEquals(Driver.class, driver.getClass());
        return driver;
    }

    private static Properties invalidProperties() {
        Properties info = new Properties();
        info.put("user", Integer.valueOf(7));
        return info;
    }

    /** Child JVM entry point for the native loading assertions. */
    public static final class ColdStart {
        private ColdStart() {
        }

        /** Loads and queries the driver before any connection is attempted. */
        public static void main(String[] args) throws ClassNotFoundException {
            Class.forName("org.stuntgres.Driver");
            assertFalse(PqLibrary.isLoaded(), "class initialization loaded the native library");
            assertTrue(new Driver().acceptsURL(HARNESS_FORM));
            assertFalse(PqLibrary.isLoaded(), "acceptsURL loaded the native library");
        }
    }
}
