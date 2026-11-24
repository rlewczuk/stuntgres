package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.Feature;
import org.stuntgres.pq.NativeLoader;
import org.stuntgres.pq.PqLibrary;

@DatabaseTest
@Modes(Mode.SERVER)
class ServerModeTest {
    @Test
    void theClassHasItsOwnDatabase(TestDatabase db) throws Exception {
        String url = "jdbc:postgresql://" + db.host() + ":" + db.port() + "/" + db.name();
        try (Connection connection = DriverManager.getConnection(url, db.user(), db.password());
                Statement statement = connection.createStatement();
                ResultSet result = statement.executeQuery(
                    "SELECT current_database(), current_user")) {
            assertTrue(result.next());
            assertEquals(db.name(), result.getString(1));
            assertEquals("stuntgres", result.getString(2));
            assertFalse(result.next());
        }
        assertTrue(db.name().matches("t\\d{3}"));
    }

    @Test
    void serverModeLoadsLibpq18(TestDatabase db) throws Exception {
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

    @Test
    void databasesAreSeparateEngines(TestDatabase db) throws Exception {
        String own = "jdbc:postgresql://" + db.host() + ":" + db.port() + "/" + db.name();
        try (Connection connection = DriverManager.getConnection(own, db.user(), db.password());
                Statement statement = connection.createStatement()) {
            statement.execute("CREATE TABLE only_here (a int4)");
        }
        String other = "t063".equals(db.name()) ? "t062" : "t063";
        String url = "jdbc:postgresql://" + db.host() + ":" + db.port() + "/" + other;
        try (Connection connection = DriverManager.getConnection(url, db.user(), db.password());
                Statement statement = connection.createStatement();
                ResultSet result = statement.executeQuery(
                    "SELECT count(*) FROM pg_class WHERE relname = 'only_here'")) {
            assertTrue(result.next());
            assertEquals(0, result.getInt(1));
            assertFalse(result.next());
        }
    }

    @Test
    void databaseOutsideThePoolIsRefused(TestDatabase db) {
        String url = "jdbc:postgresql://" + db.host() + ":" + db.port() + "/not_granted";
        assertThrows(SQLException.class, () -> {
            try (Connection connection = DriverManager.getConnection(
                    url, db.user(), db.password())) {
                throw new AssertionError("ungranted database accepted: " + connection.getCatalog());
            }
        });
    }
}
