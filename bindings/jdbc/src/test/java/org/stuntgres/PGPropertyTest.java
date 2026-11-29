package org.stuntgres;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.DriverPropertyInfo;
import java.util.HashSet;
import java.util.Properties;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.jdbc.AutoSave;
import org.stuntgres.jdbc.PreferQueryMode;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

@UnitTest
class PGPropertyTest {
    @Test
    void ninetyTwoConstantsInOrder() {
        String[] names = ("""
                ADAPTIVE_FETCH ADAPTIVE_FETCH_MAXIMUM ADAPTIVE_FETCH_MINIMUM
                ALLOW_ENCODING_CHANGES APPLICATION_NAME ASSUME_MIN_SERVER_VERSION
                AUTHENTICATION_PLUGIN_CLASS_NAME AUTOSAVE BINARY_TRANSFER
                BINARY_TRANSFER_DISABLE BINARY_TRANSFER_ENABLE CANCEL_SIGNAL_TIMEOUT
                CHANNEL_BINDING CLASS_LOADER_STRATEGY CLEANUP_SAVEPOINTS CONNECT_EXECUTOR
                CONNECT_EXECUTOR_ARG CONNECT_TIMEOUT CONVERT_BOOLEAN_TO_NUMERIC CURRENT_SCHEMA
                DATABASE_METADATA_CACHE_FIELDS DATABASE_METADATA_CACHE_FIELDS_MIB
                DEFAULT_ROW_FETCH_SIZE DISABLE_COLUMN_SANITISER ESCAPE_SYNTAX_CALL_MODE
                FLUSH_CACHE_ON_DDL GROUP_STARTUP_PARAMETERS GSS_ENC_MODE GSS_LIB
                GSS_RESPONSE_TIMEOUT GSS_USE_DEFAULT_CREDS HIDE_UNPRIVILEGED_OBJECTS
                HOST_RECHECK_SECONDS JAAS_APPLICATION_NAME JAAS_LOGIN KERBEROS_SERVER_NAME
                LOAD_BALANCE_HOSTS LOCAL_SOCKET_ADDRESS LOGGER_FILE LOGGER_LEVEL LOGIN_TIMEOUT
                LOG_SERVER_ERROR_DETAIL LOG_UNCLOSED_CONNECTIONS MAX_RESULT_BUFFER
                MAX_SEND_BUFFER_SIZE OPTIONS PASSWORD PEM_KEY_ALGORITHM PG_DBNAME PG_HOST PG_PORT
                PREFER_QUERY_MODE PREPARED_STATEMENT_CACHE_QUERIES PREPARED_STATEMENT_CACHE_SIZE_MIB
                PREPARE_THRESHOLD PROTOCOL_VERSION QUERY_TIMEOUT QUOTE_RETURNING_IDENTIFIERS
                READ_ONLY READ_ONLY_MODE RECEIVE_BUFFER_SIZE REPLICATION REQUIRE_AUTH
                REWRITE_BATCHED_INSERTS REWRITE_BATCHED_INSERTS_SIZE SCRAM_MAX_ITERATIONS
                SEND_BUFFER_SIZE SERVICE SOCKET_FACTORY SOCKET_FACTORY_ARG SOCKET_TIMEOUT SSL
                SSL_CERT SSL_FACTORY SSL_FACTORY_ARG SSL_HOSTNAME_VERIFIER SSL_KEY SSL_MODE
                SSL_NEGOTIATION SSL_PASSWORD SSL_PASSWORD_CALLBACK SSL_RESPONSE_TIMEOUT SSL_ROOT_CERT
                SSPI_SERVICE_CLASS STRING_TYPE TARGET_SERVER_TYPE TCP_KEEP_ALIVE TCP_NO_DELAY
                UNKNOWN_LENGTH USER USE_SPNEGO XML_FACTORY_FACTORY
                """).strip().split("\\s+");
        PGProperty[] properties = PGProperty.values();
        assertEquals(92, properties.length);
        assertEquals(92, names.length);
        assertSame(PGProperty.ADAPTIVE_FETCH, properties[0]);
        assertSame(PGProperty.XML_FACTORY_FACTORY, properties[91]);
        Set<String> propertyNames = new HashSet<>();
        for (int i = 0; i < properties.length; i++) {
            assertEquals(names[i], properties[i].name());
            assertTrue(propertyNames.add(properties[i].getName()));
            assertSame(properties[i], PGProperty.forName(properties[i].getName()));
            assertFalse(properties[i].getDescription().isBlank());
        }
        // pgjdbc PGProperty.forName null/case behavior: property-probe.log:42-43.
        assertNull(PGProperty.forName("nosuch"));
        assertNull(PGProperty.forName(null));
        assertNull(PGProperty.forName("AUTOSAVE"));
    }

    @Test
    void defaults() {
        PGProperty[] rows = {PGProperty.PREPARE_THRESHOLD, PGProperty.PG_PORT, PGProperty.AUTOSAVE,
                PGProperty.APPLICATION_NAME, PGProperty.SSL_FACTORY, PGProperty.UNKNOWN_LENGTH,
                PGProperty.PG_HOST, PGProperty.BINARY_TRANSFER_DISABLE,
                PGProperty.ADAPTIVE_FETCH_MAXIMUM, PGProperty.CONNECT_TIMEOUT};
        String[] names = {"prepareThreshold", "PGPORT", "autosave", "ApplicationName", "sslfactory",
                "unknownLength", "PGHOST", "binaryTransferDisable", "adaptiveFetchMaximum",
                "connectTimeout"};
        String[] values = {"5", "5432", "never", "stuntgres JDBC Driver", null, "2147483647",
                "localhost", "", "-1", "10"};
        for (int i = 0; i < rows.length; i++) {
            assertEquals(names[i], rows[i].getName());
            assertEquals(values[i], rows[i].getDefaultValue());
        }
    }

    @Test
    void choices() {
        assertArrayEquals(new String[] {"always", "never", "conservative"},
                PGProperty.AUTOSAVE.getChoices());
        assertNull(PGProperty.PREPARE_THRESHOLD.getChoices());
        // pgjdbc PGProperty.getChoices aliases its array: property-probe.log:44.
        assertSame(PGProperty.AUTOSAVE.getChoices(), PGProperty.AUTOSAVE.getChoices());
    }

    @Test
    void requiredFlags() {
        for (PGProperty property : PGProperty.values()) {
            assertEquals(property == PGProperty.PG_DBNAME || property == PGProperty.USER,
                    property.isRequired(), property.name());
        }
    }

    @Test
    void typedAccessors() throws PSQLException {
        Properties properties = new Properties();
        PGProperty threshold = PGProperty.PREPARE_THRESHOLD;
        assertEquals("5", threshold.getOrDefault(properties));
        assertNull(threshold.getOrNull(properties));
        assertFalse(threshold.isPresent(properties));
        // pgjdbc PGProperty.getInteger uses enum defaults: property-probe.log:8.
        assertEquals(5, threshold.getInt(properties));
        assertEquals(Integer.valueOf(5), threshold.getInteger(properties));
        assertEquals(5, threshold.getIntNoCheck(properties));
        threshold.set(properties, "7");
        assertEquals("7", threshold.getOrDefault(properties));
        assertEquals("7", threshold.getOrNull(properties));
        assertEquals(7, threshold.getInt(properties));
        assertTrue(threshold.isPresent(properties));
        threshold.set(properties, -7);
        assertEquals("-7", properties.getProperty("prepareThreshold"));
        threshold.set(properties, (String) null);
        assertFalse(properties.containsKey("prepareThreshold"));
        assertFalse(threshold.isPresent(properties));
        properties.put("prepareThreshold", 99);
        assertEquals("5", threshold.getOrDefault(properties));
        assertNull(threshold.getOrNull(properties));
        assertFalse(threshold.isPresent(properties));
        PGProperty bool = PGProperty.READ_ONLY;
        bool.set(properties, true);
        assertEquals("true", properties.getProperty("readOnly"));
        bool.set(properties, false);
        assertEquals("false", properties.getProperty("readOnly"));
        for (String value : new String[] {"true", "TrUe", "false", "1", " true"}) {
            bool.set(properties, value);
            assertEquals(value.equals("true") || value.equals("TrUe"), bool.getBoolean(properties));
        }
        assertFalse(PGProperty.MAX_RESULT_BUFFER.getBoolean(properties));
        // pgjdbc getInteger/getInt absent behavior: property-probe.log:9-10.
        assertNull(PGProperty.MAX_RESULT_BUFFER.getInteger(properties));
        // Explicit CORE 3.4 override: pgjdbc getIntNoCheck throws (property-probe.log:11).
        assertEquals(0, PGProperty.MAX_RESULT_BUFFER.getIntNoCheck(properties));
        numericError(PGProperty.MAX_RESULT_BUFFER, properties,
                "Invalid value for maxResultBuffer: null.", false);
        PGProperty.STRING_TYPE.set(properties, "bogus");
        PGProperty.REPLICATION.set(properties, "yes");
        PGProperty.CHANNEL_BINDING.set(properties, "bogus");
        assertEquals("bogus", properties.getProperty("stringtype"));
        assertEquals("yes", properties.getProperty("replication"));
        assertEquals("bogus", properties.getProperty("channelBinding"));
    }

    @Test
    void numericEdges() throws PSQLException {
        Properties properties = new Properties();
        PGProperty threshold = PGProperty.PREPARE_THRESHOLD;
        String[] valid = {"-2147483648", "2147483647"};
        int[] expected = {-2147483648, 2147483647};
        for (int i = 0; i < valid.length; i++) {
            threshold.set(properties, valid[i]);
            assertEquals(expected[i], threshold.getInt(properties));
            assertEquals(Integer.valueOf(expected[i]), threshold.getInteger(properties));
            assertEquals(expected[i], threshold.getIntNoCheck(properties));
        }
        // pgjdbc getInt/getInteger/getIntNoCheck errors: property-probe.log:12-26.
        for (String value : new String[] {"x", "", " 7", "1.0", "2147483648"}) {
            threshold.set(properties, value);
            numericError(threshold, properties, "Invalid value for prepareThreshold: " + value + ".",
                    true);
            assertThrows(NumberFormatException.class, () -> threshold.getIntNoCheck(properties));
        }
    }

    @Test
    void propertiesDefaultsAreSeen() throws PSQLException {
        Properties defaults = new Properties();
        defaults.setProperty("prepareThreshold", "7");
        Properties child = new Properties(defaults);
        PGProperty threshold = PGProperty.PREPARE_THRESHOLD;
        // pgjdbc PGProperty inherited/local/non-String reads: property-probe.log:4-7,27-28.
        assertEquals("7", threshold.getOrDefault(child));
        assertEquals("7", threshold.getOrNull(child));
        assertEquals(7, threshold.getInt(child));
        assertEquals(Integer.valueOf(7), threshold.getInteger(child));
        assertEquals(7, threshold.getIntNoCheck(child));
        assertFalse(threshold.isPresent(child));
        threshold.set(child, "9");
        assertEquals("9", threshold.getOrDefault(child));
        assertEquals(9, threshold.getInt(child));
        assertTrue(threshold.isPresent(child));
        assertEquals("7", defaults.getProperty("prepareThreshold"));
        threshold.set(child, (String) null);
        assertFalse(child.containsKey("prepareThreshold"));
        assertEquals("7", threshold.getOrNull(child));
        assertFalse(threshold.isPresent(child));
        child.put("prepareThreshold", 99);
        assertEquals("7", threshold.getOrDefault(child));
        assertEquals("7", threshold.getOrNull(child));
        assertEquals(7, threshold.getInt(child));
        assertFalse(threshold.isPresent(child));
        assertEquals("7", defaults.getProperty("prepareThreshold"));
    }

    @Test
    void getSetStringReadsOnlyLocalStrings() {
        Properties defaults = new Properties();
        defaults.setProperty("queryTimeout", "5");
        Properties properties = new Properties(defaults);
        PGProperty queryTimeout = PGProperty.QUERY_TIMEOUT;
        assertNull(queryTimeout.getSetString(properties));       // inherited default
        assertFalse(queryTimeout.isPresent(properties));
        properties.setProperty("queryTimeout", "7");             // local String
        assertEquals("7", queryTimeout.getSetString(properties));
        assertTrue(queryTimeout.isPresent(properties));
        properties.put("queryTimeout", 99);                      // local non-String
        assertNull(queryTimeout.getSetString(properties));
        assertFalse(queryTimeout.isPresent(properties));
        assertNull(PGProperty.PREPARE_THRESHOLD.getSetString(new Properties())); // absent
    }

    @Test
    void driverPropertyInfo() {
        Properties properties = new Properties();
        PGProperty.AUTOSAVE.set(properties, "always");
        DriverPropertyInfo info = PGProperty.AUTOSAVE.toDriverPropertyInfo(properties);
        assertEquals("autosave", info.name);
        assertEquals("always", info.value);
        assertFalse(info.required);
        assertFalse(info.description.isBlank());
        assertEquals(PGProperty.AUTOSAVE.getDescription(), info.description);
        assertArrayEquals(new String[] {"always", "never", "conservative"}, info.choices);
        // pgjdbc PGProperty.toDriverPropertyInfo shares choices: property-probe.log:45.
        assertSame(PGProperty.AUTOSAVE.getChoices(), info.choices);
        assertNotSame(info, PGProperty.AUTOSAVE.toDriverPropertyInfo(properties));
        String description = info.description;
        info.name = "changed";
        info.value = "changed";
        info.required = true;
        info.description = "changed";
        assertEquals("autosave", PGProperty.AUTOSAVE.getName());
        assertEquals("never", PGProperty.AUTOSAVE.getDefaultValue());
        assertEquals("always", PGProperty.AUTOSAVE.getOrDefault(properties));
        assertFalse(PGProperty.AUTOSAVE.isRequired());
        assertEquals(description, PGProperty.AUTOSAVE.getDescription());
        DriverPropertyInfo database = PGProperty.PG_DBNAME.toDriverPropertyInfo(properties);
        assertEquals("PGDBNAME", database.name);
        assertNull(database.value);
        assertTrue(database.required);
        assertNull(database.choices);
        assertEquals("5", PGProperty.PREPARE_THRESHOLD.toDriverPropertyInfo(properties).value);
    }

    @Test
    void enums() {
        assertArrayEquals(new AutoSave[] {AutoSave.NEVER, AutoSave.ALWAYS, AutoSave.CONSERVATIVE},
                AutoSave.values());
        String[] auto = {"never", "always", "conservative"};
        String[] mixed = {"NeVeR", "AlWaYs", "CoNsErVaTiVe"};
        // pgjdbc AutoSave.of case/null/errors: property-probe.log:29-34.
        for (int i = 0; i < auto.length; i++) {
            assertEquals(auto[i], AutoSave.values()[i].value());
            assertSame(AutoSave.values()[i], AutoSave.of(auto[i]));
            assertSame(AutoSave.values()[i], AutoSave.of(mixed[i]));
        }
        assertThrows(IllegalArgumentException.class, () -> AutoSave.of("bogus"));
        assertThrows(NullPointerException.class, () -> AutoSave.of(null));
        PreferQueryMode[] modes = {PreferQueryMode.SIMPLE, PreferQueryMode.EXTENDED_FOR_PREPARED,
                PreferQueryMode.EXTENDED, PreferQueryMode.EXTENDED_CACHE_EVERYTHING};
        assertArrayEquals(modes, PreferQueryMode.values());
        String[] query = {"simple", "extendedForPrepared", "extended", "extendedCacheEverything"};
        // pgjdbc PreferQueryMode.of exact matching/fallback: property-probe.log:35-41.
        for (int i = 0; i < modes.length; i++) {
            assertEquals(query[i], modes[i].value());
            assertSame(modes[i], PreferQueryMode.of(query[i]));
        }
        assertSame(PreferQueryMode.EXTENDED, PreferQueryMode.of("bogus"));
        assertSame(PreferQueryMode.EXTENDED, PreferQueryMode.of("SIMPLE"));
        assertSame(PreferQueryMode.EXTENDED, PreferQueryMode.of(null));
    }

    private static void numericError(PGProperty property, Properties properties, String message,
            boolean nullableToo) {
        Executable[] reads = nullableToo
                ? new Executable[] {() -> property.getInt(properties),
                        () -> property.getInteger(properties)}
                : new Executable[] {() -> property.getInt(properties)};
        for (Executable read : reads) {
            PSQLException error = assertThrows(PSQLException.class, read);
            assertEquals(PSQLException.class, error.getClass());
            assertEquals("22023", error.getSQLState());
            assertEquals(message, error.getMessage());
            assertEquals(NumberFormatException.class, error.getCause().getClass());
        }
    }
}
