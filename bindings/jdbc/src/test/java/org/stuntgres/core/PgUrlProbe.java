package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.DriverManager;
import java.sql.SQLException;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import org.stuntgres.Driver;
import org.stuntgres.util.PSQLException;

final class PgUrlProbe {
    static final String PROPERTY = "stuntgres.jdbc.acceptPostgresqlUrls";
    private static final String POSTGRESQL_URL = "jdbc:postgresql://h/db";
    private static final String STUNTGRES_URL = "jdbc:stuntgres://h/db";
    private static final String MALFORMED_URL = "jdbc:postgresql:/";
    private static final String PARSE_ERROR = "Unable to parse URL";
    private static final String PROPERTY_ERROR = "Connection property values must be strings.";

    private PgUrlProbe() {
    }

    /** Runs the named scenario with the specified startup property, if any. */
    public static void main(String[] args) throws SQLException {
        assertEquals(args.length == 1 ? null : args[1], System.getProperty(PROPERTY));
        switch (args[0]) {
            case "defaultOff" -> defaultOff();
            case "optIn" -> optIn();
            case "otherValuesOff" -> assertForeign(new Driver(), POSTGRESQL_URL);
            case "otherValuesOn" -> assertTrue(new Driver().acceptsURL(POSTGRESQL_URL));
            case "stuntgresUrlsUnaffected" -> {
                // pgjdbc 42.7.13 connect returned null for this prefix; Stuntgres owns it.
                assertTrue(new Driver().acceptsURL(STUNTGRES_URL));
            }
            case "bothDrivers" -> bothDrivers();
            default -> throw new AssertionError("Unknown scenario: " + args[0]);
        }
    }

    private static void defaultOff() throws SQLException {
        Driver driver = new Driver();
        assertForeign(driver, POSTGRESQL_URL);
        assertNull(driver.connect(POSTGRESQL_URL, new Properties()));
    }

    private static void optIn() throws SQLException {
        Driver driver = new Driver();
        // Pinned pgjdbc 42.7.13 acceptsURL accepted the lowercase PostgreSQL prefix.
        assertTrue(driver.acceptsURL(POSTGRESQL_URL));
        assertNotNull(Driver.parseURL(POSTGRESQL_URL, null));
        assertParsedProperties();

        // Pinned pgjdbc acceptsURL rejected the mixed-case prefix and the single slash.
        assertForeign(driver, "jdbc:PostgreSQL://h/db");
        assertFalse(driver.acceptsURL(MALFORMED_URL));
        assertNull(Driver.parseURL(MALFORMED_URL, null));
        assertConnectFailure(driver, MALFORMED_URL, new Properties(), PARSE_ERROR);
        assertNull(Driver.parseURL("jdbc:postgresql://h/d%zz", null));

        Properties invalid = invalidProperties();
        assertConnectFailure(driver, POSTGRESQL_URL, invalid, PROPERTY_ERROR);
        assertConnectFailure(driver, MALFORMED_URL, invalid, PROPERTY_ERROR);

        System.setProperty(PROPERTY, "false");
        assertFalse(driver.acceptsURL(POSTGRESQL_URL));
        assertNull(Driver.parseURL(POSTGRESQL_URL, null));
        assertNull(driver.connect(MALFORMED_URL, new Properties()));

        System.setProperty(PROPERTY, "true");
        assertTrue(driver.acceptsURL(POSTGRESQL_URL));
        assertNotNull(Driver.parseURL(POSTGRESQL_URL, null));
        assertConnectFailure(driver, MALFORMED_URL, new Properties(), PARSE_ERROR);
    }

    private static void assertParsedProperties() {
        String suffix = "//h:5433,h2/d%20b?user=url&ApplicationName=from%20url";
        Properties defaults = new Properties();
        defaults.setProperty("user", "caller");
        defaults.setProperty("password", "fixture");
        defaults.setProperty("ApplicationName", "caller app");

        Properties postgres = assertParsed("jdbc:postgresql:" + suffix, defaults);
        Properties stuntgres = assertParsed("jdbc:stuntgres:" + suffix, defaults);
        assertEquals(Map.of("user", "caller", "password", "fixture",
                "ApplicationName", "caller app"), defaults);

        // CORE 3.1 requires live defaults rather than pgjdbc's flattened properties.
        defaults.setProperty("password", "updated");
        for (Properties parsed : List.of(postgres, stuntgres)) {
            assertEquals("updated", parsed.getProperty("password"));
            assertEquals("url", parsed.getProperty("user"));
            assertEquals("from url", parsed.getProperty("ApplicationName"));
        }
    }

    private static Properties assertParsed(String url, Properties defaults) {
        Properties parsed = Driver.parseURL(url, defaults);
        assertNotNull(parsed, url);
        // Pinned pgjdbc parseURL returned these effective values, including password.
        assertEquals(Map.of("PGHOST", "h,h2", "PGPORT", "5433,5432", "PGDBNAME", "d b",
                "user", "url", "ApplicationName", "from url"), parsed, url);
        assertEquals("fixture", parsed.getProperty("password"), url);
        return parsed;
    }

    private static void assertForeign(Driver driver, String url) throws SQLException {
        assertFalse(driver.acceptsURL(url), url);
        assertNull(Driver.parseURL(url, null), url);
        assertNull(driver.connect(url, invalidProperties()), url);
    }

    private static Properties invalidProperties() {
        Properties info = new Properties();
        info.put("user", Integer.valueOf(7));
        return info;
    }

    private static void assertConnectFailure(Driver driver, String url, Properties info,
            String message) {
        PSQLException failure = assertSqlState(PSQLException.class, "99999",
                () -> driver.connect(url, info));
        assertEquals(message, failure.getMessage(), url);
    }

    private static void bothDrivers() {
        DriverManager.getDrivers();
        new Driver().acceptsURL(POSTGRESQL_URL);
        List<String> drivers = Collections.list(DriverManager.getDrivers()).stream()
                .map(driver -> driver.getClass().getName()).toList();
        assertTrue(drivers.contains("org.stuntgres.Driver"), drivers::toString);
        // Pinned pgjdbc was visible as org.postgresql.Driver in DriverManager.getDrivers().
        assertTrue(drivers.contains("org.postgresql.Driver"), drivers::toString);
    }
}
