package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

import java.sql.SQLException;
import java.util.Properties;
import java.util.SimpleTimeZone;
import java.util.TimeZone;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

@UnitTest
class ConninfoBuilderTest {
    // Independently fixed CORE 3.2 literals, not output exposed by pgjdbc.
    private static final String HEAD =
            "host='localhost' port='5432' user='postgres' dbname='db'";
    private static final String AFTER_APP = " sslmode='disable' gssencmode='disable'"
            + " options='-c DateStyle=ISO -c TimeZone=";
    private static final String SETTINGS =
            " client_encoding='UTF8' application_name='stuntgres JDBC Driver'" + AFTER_APP;
    private static final String MINIMAL = HEAD + SETTINGS + "UTC'";

    @Test
    void minimal() throws SQLException {
        assertBuild(props("PGDBNAME", "db"), MINIMAL);
    }

    @Test
    void databaseDefaultsToUser() throws SQLException {
        assertBuild(props("user", "u"),
                "host='localhost' port='5432' user='u' dbname='u'" + SETTINGS + "UTC'");
        String fallback = "host='localhost' port='5432' user='postgres' dbname='postgres'"
                + SETTINGS + "UTC'";
        assertBuild(props(), fallback);
        assertBuild(props("user", "", "PGDBNAME", ""), fallback);
        assertBuild(props("user", "u", "PGDBNAME", ""),
                "host='localhost' port='5432' user='u' dbname='u'" + SETTINGS + "UTC'");
    }

    @Test
    void explicitDefaultsAndOverrides() throws SQLException {
        Properties defaults = props("PGHOST", "h", "PGPORT", "7", "user", "u", "PGDBNAME", "d");
        String explicit = "host='h' port='7' user='u' dbname='d'" + SETTINGS + "UTC'";
        assertBuild(defaults, explicit);
        Properties info = new Properties(defaults);
        assertBuild(info, explicit);
        info.putAll(props("PGHOST", "", "PGPORT", "", "user", "", "PGDBNAME", ""));
        assertBuild(info, "host='localhost' port='' user='postgres' dbname='postgres'"
                + SETTINGS + "UTC'");
        assertEquals(props("PGHOST", "h", "PGPORT", "7", "user", "u", "PGDBNAME", "d"), defaults);
        assertBuild(props("PGDBNAME", "db", "PGHOST", "h1,h2", "PGPORT", "1,5432"),
                "host='h1,h2' port='1,5432' user='postgres' dbname='db'" + SETTINGS + "UTC'");
    }

    @Test
    void passwordOnlyWhenPresent() throws SQLException {
        assertBuild(props("PGDBNAME", "db", "password", "p"),
                HEAD + " password='p'" + SETTINGS + "UTC'");
        Properties defaults = props("PGDBNAME", "db", "password", "p");
        Properties info = new Properties(defaults);
        assertBuild(info, HEAD + " password='p'" + SETTINGS + "UTC'");
        info.setProperty("password", "");
        assertBuild(info, HEAD + " password=''" + SETTINGS + "UTC'");
        assertBuild(props("PGDBNAME", "db", "password", ""),
                HEAD + " password=''" + SETTINGS + "UTC'");
        assertEquals(props("PGDBNAME", "db", "password", "p"), defaults);
    }

    @Test
    void applicationNameProperty() throws SQLException {
        Properties defaults = props("PGDBNAME", "db", "ApplicationName", "app");
        String app = HEAD + " client_encoding='UTF8' application_name='app'" + AFTER_APP + "UTC'";
        assertBuild(defaults, app);
        Properties info = new Properties(defaults);
        assertBuild(info, app);
        info.setProperty("ApplicationName", "");
        assertBuild(info, HEAD + " client_encoding='UTF8' application_name=''" + AFTER_APP + "UTC'");
    }

    @Test
    void currentSchema() throws SQLException {
        Properties defaults = props("PGDBNAME", "db", "currentSchema", "public");
        assertBuild(defaults, HEAD + SETTINGS + "UTC -c search_path=public'");
        Properties info = new Properties(defaults);
        assertBuild(info, HEAD + SETTINGS + "UTC -c search_path=public'");
        info.setProperty("currentSchema", "");
        assertBuild(info, HEAD + SETTINGS + "UTC -c search_path='");
    }

    @Test
    void optionsProperty() throws SQLException {
        Properties defaults = props("PGDBNAME", "db", "options", "-c work_mem=4MB");
        assertBuild(defaults, HEAD + SETTINGS + "UTC -c work_mem=4MB'");
        Properties info = new Properties(defaults);
        assertBuild(info, HEAD + SETTINGS + "UTC -c work_mem=4MB'");
        info.putAll(props("currentSchema", "public", "options", "-c search_path=other"));
        assertBuild(info, HEAD + SETTINGS + "UTC -c search_path=public -c search_path=other'");
        info.remove("currentSchema");
        info.setProperty("options", "");
        assertBuild(info, HEAD + SETTINGS + "UTC '");
        info.setProperty("options", "-c x=a\\b 'raw'");
        assertBuild(info, HEAD + SETTINGS + "UTC -c x=a\\\\b \\'raw\\''");
    }

    @Test
    void zoneSign() throws SQLException {
        Properties info = props("PGDBNAME", "db");
        assertBuild(info, TimeZone.getTimeZone("GMT+02:00"), HEAD + SETTINGS + "GMT-02:00'");
        assertBuild(info, TimeZone.getTimeZone("GMT-02:00"), HEAD + SETTINGS + "GMT+02:00'");
        assertBuild(info, TimeZone.getTimeZone("Europe/Warsaw"),
                HEAD + SETTINGS + "Europe/Warsaw'");
        assertBuild(info, new SimpleTimeZone(0, "GMT+2"), HEAD + SETTINGS + "GMT+2'");
        assertBuild(info, new SimpleTimeZone(0, "GMT+99:99"), HEAD + SETTINGS + "GMT-99:99'");
    }

    @Test
    void optionsEscaping() throws SQLException {
        assertBuild(props("PGDBNAME", "db", "password", "it's", "currentSchema", "a b\\c"),
                HEAD + " password='it\\'s'" + SETTINGS + "UTC -c search_path=a\\\\ b\\\\\\\\c'");
        assertBuild(props("PGDBNAME", "db", "password", "a\\b"),
                HEAD + " password='a\\\\b'" + SETTINGS + "UTC'");
        assertBuild(props("PGDBNAME", "db"), new SimpleTimeZone(0, "a b\\c"),
                HEAD + SETTINGS + "a\\\\ b\\\\\\\\c'");
        // CORE escapes only ASCII space/backslash, not other whitespace or NUL.
        assertBuild(props("PGDBNAME", "db", "currentSchema", "a\tb\nc\r\f\u000bd"),
                new SimpleTimeZone(0, "z\tw"),
                HEAD + SETTINGS + "z\tw -c search_path=a\tb\nc\r\f\u000bd'");
        assertBuild(props("PGDBNAME", "db", "password", "a\0b"),
                HEAD + " password='a\0b'" + SETTINGS + "UTC'");
    }

    @Test
    void ignoredPropertiesAreNotPassed() throws SQLException {
        assertBuild(props("PGDBNAME", "db", "sslmode", "require", "gssEncMode", "require",
                "socketTimeout", "5", "prepareThreshold", "1", "custom", "x", "service", "x"),
                MINIMAL);
        assertBuild(props("PGDBNAME", "db", "protocolVersion", "4", "binaryTransfer", "arbitrary",
                "preferQueryMode", "unknown", "autosave", "unknown", "maxResultBuffer", "text"),
                MINIMAL);
    }

    @Test
    void rejected() {
        // Main's bounded diagnostic disposition, not observed pgjdbc messages.
        for (String value : new String[] {"bogus", "", "VARCHAR", "Unspecified", "varchar "}) {
            rejection(props("PGDBNAME", "db", "stringtype", value), "22023",
                    "Invalid value for stringtype: " + value + ".");
        }
        for (String value : new String[] {"database", "", "False", " false"}) {
            rejection(props("PGDBNAME", "db", "replication", value), "0A000",
                    "Invalid value for replication: " + value + ".");
        }
        rejection(new Properties(props("stringtype", "bogus")), "22023",
                "Invalid value for stringtype: bogus.");
        rejection(new Properties(props("replication", "database")), "0A000",
                "Invalid value for replication: database.");
    }

    @Test
    void allowedLiteralChoices() throws SQLException {
        for (String value : new String[] {"varchar", "unspecified"}) {
            assertBuild(props("PGDBNAME", "db", "stringtype", value, "replication", "false"),
                    MINIMAL);
            assertBuild(new Properties(props("PGDBNAME", "db", "stringtype", value,
                    "replication", "false")), MINIMAL);
        }
    }

    @Test
    void allIntegerAccessorsRejectBadValues() {
        // CORE's explicit int bean inventory: independent property names, not enum iteration.
        for (String name : new String[] {"defaultRowFetchSize", "queryTimeout", "loginTimeout",
                "gssResponseTimeout", "scramMaxIterations", "sslResponseTimeout",
                "adaptiveFetchMaximum", "adaptiveFetchMinimum", "cancelSignalTimeout",
                "connectTimeout", "databaseMetadataCacheFields", "databaseMetadataCacheFieldsMiB",
                "hostRecheckSeconds", "maxSendBufferSize", "preparedStatementCacheQueries",
                "preparedStatementCacheSizeMiB", "prepareThreshold", "protocolVersion",
                "receiveBufferSize", "reWriteBatchedInsertsSize", "sendBufferSize", "socketTimeout",
                "unknownLength"}) {
            numericError(props("PGDBNAME", "db", name, "x"), name, "x");
            numericError(new Properties(props(name, "x")), name, "x");
        }
    }

    @Test
    void integerSyntaxWithoutExtraRangeRestrictions() throws SQLException {
        for (String value : new String[] {" 1", "2147483648", "1.5"}) {
            numericError(props("PGDBNAME", "db", "loginTimeout", value), "loginTimeout", value);
        }
        for (String value : new String[] {"-1", "+1", "01"}) {
            assertBuild(props("PGDBNAME", "db", "loginTimeout", value), MINIMAL);
        }
    }

    @Test
    void inputsStayOwnedByCaller() throws SQLException {
        Properties defaults = props("PGDBNAME", "db", "password", "p", "custom", "keep");
        Properties before = (Properties) defaults.clone();
        Properties info = new Properties(defaults);
        TimeZone zone = new SimpleTimeZone(1234, "GMT+02:00");
        assertBuild(info, zone, HEAD + " password='p'" + SETTINGS + "GMT-02:00'");
        assertEquals(before, defaults);
        info.setProperty("loginTimeout", "x");
        numericError(info, "loginTimeout", "x");
        assertEquals(before, defaults);
        defaults.setProperty("password", "changed");
        info.remove("loginTimeout");
        assertBuild(info, zone, HEAD + " password='changed'" + SETTINGS + "GMT-02:00'");
    }

    private static void assertBuild(Properties info, String expected) throws SQLException {
        assertBuild(info, TimeZone.getTimeZone("UTC"), expected);
    }

    private static void assertBuild(Properties info, TimeZone zone, String expected)
            throws SQLException {
        Properties before = (Properties) info.clone();
        TimeZone zoneBefore = (TimeZone) zone.clone();
        assertEquals(expected, ConninfoBuilder.build(info, zone));
        assertEquals(before, info);
        assertEquals(zoneBefore, zone);
    }

    private static SQLException rejection(Properties info, String state, String message) {
        Properties before = (Properties) info.clone();
        TimeZone zone = TimeZone.getTimeZone("UTC");
        TimeZone zoneBefore = (TimeZone) zone.clone();
        SQLException error = assertThrows(SQLException.class,
                () -> ConninfoBuilder.build(info, zone));
        assertEquals(PSQLException.class, error.getClass());
        assertEquals(state, error.getSQLState());
        assertEquals(message, error.getMessage());
        assertEquals(before, info);
        assertEquals(zoneBefore, zone);
        return error;
    }

    private static void numericError(Properties info, String name, String value) {
        SQLException error = rejection(info, "22023",
                "Invalid value for " + name + ": " + value + ".");
        assertEquals(NumberFormatException.class, error.getCause().getClass());
        assertEquals("For input string: \"" + value + "\"", error.getCause().getMessage());
    }

    private static Properties props(String... entries) {
        Properties result = new Properties();
        for (int i = 0; i < entries.length; i += 2) {
            result.setProperty(entries[i], entries[i + 1]);
        }
        return result;
    }
}
