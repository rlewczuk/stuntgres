package org.stuntgres;

import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.SQLException;
import java.util.List;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.NativeOnly;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

/**
 * Cluster control through {@link Stuntgres} and {@code PGConnection} on a real libspq
 * engine: cluster drop, database reset, dump and restore.
 */
@DatabaseTest
@NativeOnly
class ClusterControlTest {
    private static final String DROP_CLUSTER_GONE_COUNT =
            "SELECT count(*) FROM pg_catalog.pg_class WHERE relname = 'drop_cluster_gone'";
    private static final String RESET_GONE_COUNT =
            "SELECT count(*) FROM pg_catalog.pg_class WHERE relname = 'reset_gone'";

    @Test
    void nativeVersion() throws SQLException {
        String version = Stuntgres.nativeVersion();
        Driver driver = new Driver();
        String[] parts = version.split("\\.");
        assertTrue(parts.length >= 2, version);
        assertEquals(driver.getMajorVersion(), Integer.parseInt(parts[0]), version);
        assertEquals(driver.getMinorVersion(), Integer.parseInt(parts[1]), version);
    }

    @Test
    void dropCluster(TestDatabase db) throws SQLException {
        String peerHost = db.host() + "x";
        String peerUrl = url(db, peerHost, db.name());
        try {
            try (Connection connection = connect(peerUrl, db)) {
                update(connection, "CREATE TABLE drop_cluster_gone (n int4)");
                assertEquals("1", queryString(connection, DROP_CLUSTER_GONE_COUNT));
            }
            Stuntgres.dropCluster(peerHost, db.port());
            try (Connection connection = connect(peerUrl, db)) {
                assertEquals("0", queryString(connection, DROP_CLUSTER_GONE_COUNT));
            }
        } finally {
            Stuntgres.dropCluster(peerHost, db.port());
        }
    }

    @Test
    void dropWhileConnected(TestDatabase db) throws SQLException {
        String peerHost = db.host() + "x";
        String peerUrl = url(db, peerHost, db.name());
        try {
            Connection connection = connect(peerUrl, db);
            try {
                assertSqlState(PSQLException.class, "55006",
                        () -> Stuntgres.dropCluster(peerHost, db.port()));
            } finally {
                connection.close();
            }
            assertDoesNotThrow(() -> Stuntgres.dropCluster(peerHost, db.port()));
            assertDoesNotThrow(() -> Stuntgres.dropCluster(db.host() + "u", db.port()));
        } finally {
            Stuntgres.dropCluster(peerHost, db.port());
        }
    }

    @Test
    void resetDatabase(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PGConnection pg = (PGConnection) connection;
            update(connection, "CREATE TABLE reset_gone (n int4)");
            assertEquals("1", queryString(connection, RESET_GONE_COUNT));
            try (Connection other = connect(url(db, db.host(), db.name() + "other"), db)) {
                update(other, "CREATE TABLE reset_kept (n int4)",
                        "INSERT INTO reset_kept VALUES (7)");
            }
            pg.resetDatabase();
            assertEquals("0", queryString(connection, RESET_GONE_COUNT));
            assertEquals("1", queryString(connection, "SELECT 1"));
            try (Connection other = connect(url(db, db.host(), db.name() + "other"), db)) {
                assertEquals(List.of(List.of("7")),
                        rows(other, "SELECT n FROM reset_kept ORDER BY n"));
            }
        }
    }

    @Test
    void dumpRestore(TestDatabase db) throws SQLException {
        String peerHost = db.host() + "x";
        try {
            try (Connection connection = db.connect()) {
                PGConnection pg = (PGConnection) connection;
                update(connection, "CREATE TABLE dump_restore (n int4)",
                        "INSERT INTO dump_restore VALUES (1), (2)");
                byte[] dump = pg.dump();
                assertNotNull(dump);
                assertTrue(dump.length > 0);
                update(connection, "INSERT INTO dump_restore VALUES (3)");
                assertEquals(List.of(List.of("1"), List.of("2"), List.of("3")),
                        rows(connection, "SELECT n FROM dump_restore ORDER BY n"));
                update(connection, "DROP TABLE dump_restore");
                pg.restore(dump);
                assertEquals(List.of(List.of("1"), List.of("2")),
                        rows(connection, "SELECT n FROM dump_restore ORDER BY n"));
                assertEquals("1", queryString(connection, "SELECT 1"));
                try (Connection peer = connect(url(db, peerHost, db.name()), db)) {
                    PGConnection peerPg = (PGConnection) peer;
                    peerPg.restore(dump);
                    assertEquals(List.of(List.of("1"), List.of("2")),
                            rows(peer, "SELECT n FROM dump_restore ORDER BY n"));
                }
            }
        } finally {
            Stuntgres.dropCluster(peerHost, db.port());
        }
    }

    @Test
    void inTransaction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PGConnection pg = (PGConnection) connection;
            update(connection, "CREATE TABLE txn_control (n int4)");
            byte[] dump = pg.dump();
            connection.setAutoCommit(false);
            try {
                assertEquals("1", queryString(connection, "SELECT 1"));
                assertSqlState(PSQLException.class, "25001", () -> pg.resetDatabase());
                assertSqlState(PSQLException.class, "25001", () -> pg.dump());
                assertSqlState(PSQLException.class, "25001", () -> pg.restore(dump));
            } finally {
                connection.rollback();
                connection.setAutoCommit(true);
            }
        }
    }

    @Test
    void closed(TestDatabase db) throws SQLException {
        Connection connection = db.connect();
        PGConnection pg = (PGConnection) connection;
        connection.close();
        assertSqlState(PSQLException.class, "08003", () -> pg.resetDatabase());
        assertSqlState(PSQLException.class, "08003", () -> pg.dump());
        assertSqlState(PSQLException.class, "08003", () -> pg.restore(new byte[0]));
    }

    @Test
    void badArguments(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PGConnection pg = (PGConnection) connection;
            assertSqlState(PSQLException.class, "22023", () -> Stuntgres.dropCluster(null));
            assertSqlState(PSQLException.class, "22023",
                    () -> Stuntgres.dropCluster(null, 5432));
            assertSqlState(PSQLException.class, "22023", () -> Stuntgres.dropCluster(""));
            assertSqlState(PSQLException.class, "22023",
                    () -> Stuntgres.dropCluster(db.host() + "bad", 0));
            assertSqlState(PSQLException.class, "22023",
                    () -> Stuntgres.dropCluster(db.host() + "bad", 65536));
            assertSqlState(PSQLException.class, "22023", () -> pg.restore(null));
        }
    }

    private static String url(TestDatabase db, String host, String database) {
        String base = db.jdbcUrl();
        int scheme = base.indexOf("://") + 3;
        int port = base.indexOf(':', scheme);
        int path = base.indexOf('/', port);
        return base.substring(0, scheme) + host + base.substring(port, path + 1) + database;
    }

    private static Connection connect(String url, TestDatabase db) throws SQLException {
        Properties info = new Properties();
        info.setProperty("user", db.user());
        info.setProperty("password", db.password());
        return DriverManager.getConnection(url, info);
    }
}