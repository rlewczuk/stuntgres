package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.ResultSet;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.Feature;
import org.stuntgres.pq.NativeLoader;
import org.stuntgres.pq.PqLibrary;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE})
class ContainerModeTest {
    @Test
    void theClassHasItsOwnDatabase(TestDatabase db) throws Exception {
        String url = "jdbc:postgresql://" + db.host() + ":" + db.port() + "/" + db.name();
        try (Connection connection = DriverManager.getConnection(url, db.user(), db.password());
                Statement statement = connection.createStatement()) {
            try (ResultSet result = statement.executeQuery("SELECT current_database()")) {
                assertTrue(result.next());
                assertEquals(db.name(), result.getString(1));
            }
            assertTrue(db.name().matches("t\\d{5}"));
            try (ResultSet result = statement.executeQuery(
                    "SELECT current_setting('server_version_num'), "
                    + "current_setting('server_encoding'), datcollate, datctype "
                    + "FROM pg_database WHERE datname = current_database()")) {
                assertTrue(result.next());
                assertEquals("180006", result.getString(1));
                assertEquals("UTF8", result.getString(2));
                assertEquals("C", result.getString(3));
                assertEquals("C", result.getString(4));
            }
        }
    }

    @Test
    void theDatabaseIsEmptyAndWritable(TestDatabase db) throws Exception {
        String url = "jdbc:postgresql://" + db.host() + ":" + db.port() + "/" + db.name();
        try (Connection connection = DriverManager.getConnection(url, db.user(), db.password());
                Statement statement = connection.createStatement()) {
            try (ResultSet result = statement.executeQuery(
                    "SELECT count(*) FROM pg_class WHERE relnamespace = 'public'::regnamespace")) {
                assertTrue(result.next());
                assertEquals(0, result.getInt(1));
            }
            statement.execute("CREATE TABLE harness_probe (a int4)");
        }
    }

    @Test
    @Modes(Mode.REFERENCE)
    void referenceModeConnectsThroughTheSupportApi(TestDatabase db) throws Exception {
        try (Connection connection = db.connect()) {
            assertEquals("PostgreSQL JDBC Driver", connection.getMetaData().getDriverName());
            assertEquals("42.7.13", connection.getMetaData().getDriverVersion());
        }
        assertThrows(IllegalStateException.class, db::conninfo);
    }

    @Test
    @Modes(Mode.ORACLE)
    void oracleModeLoadsLibpq18(TestDatabase db) throws Exception {
        NativeLoader.ensureLoaded();
        assertEquals("PQ", PqLibrary.prefix());
        assertEquals(180006, PqLibrary.libVersion());
        assertTrue(PqLibrary.hasFeature(Feature.CLOSE_PREPARED));
        assertTrue(PqLibrary.hasFeature(Feature.CLOSE_PORTAL));
        assertTrue(PqLibrary.hasFeature(Feature.SOCKET_POLL));
        assertTrue(PqLibrary.hasFeature(Feature.CURRENT_TIME_USEC));
        assertTrue(PqLibrary.hasFeature(Feature.CHUNKED_ROWS));
        assertFalse(PqLibrary.hasFeature(Feature.EXT_VERSION));
        assertFalse(PqLibrary.hasFeature(Feature.EXT_RESTORE));
        assertEquals("host='127.0.0.1' port='" + db.port() + "' dbname='" + db.name()
            + "' user='stuntgres' password='stuntgres' sslmode='disable'", db.conninfo());
    }
}
