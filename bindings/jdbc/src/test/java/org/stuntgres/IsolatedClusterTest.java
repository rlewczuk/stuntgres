package org.stuntgres;

import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.SQLException;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.NativeOnly;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

/** {@link IsolatedCluster} on a libspq engine: isolation, connection ownership, drop. */
@DatabaseTest
@NativeOnly
class IsolatedClusterTest {
    private static final String PROBE_COUNT =
            "SELECT count(*) FROM pg_catalog.pg_class WHERE relname = 'iso_probe'";
    private static final String TR_COUNT =
            "SELECT count(*) FROM pg_catalog.pg_class WHERE relname = 'iso_tr'";

    @Test
    void isolated(TestDatabase db) throws SQLException {
        IsolatedCluster a = IsolatedCluster.create("iso");
        IsolatedCluster b = IsolatedCluster.create("iso");
        try {
            assertNotEquals(a.name(), b.name());
            assertEquals(urlFor(db, a.name(), db.name()), a.url());
            assertEquals(urlFor(db, b.name(), db.name()), b.url());
            try (Connection first = a.connect(); Connection second = b.connect()) {
                update(first, "CREATE TABLE iso_probe (n int4)");
                assertEquals("1", queryString(first, PROBE_COUNT));
                assertEquals("0", queryString(second, PROBE_COUNT));
            }
        } finally {
            try {
                Stuntgres.dropCluster(a.name());
            } finally {
                Stuntgres.dropCluster(b.name());
            }
        }
    }

    @Test
    void tryWithResources(TestDatabase db) throws SQLException {
        IsolatedCluster cluster = IsolatedCluster.create("iso");
        String name = cluster.name();
        String url = cluster.url();
        try {
            try (cluster; Connection connection = cluster.connect()) {
                update(connection, "CREATE TABLE iso_tr (n int4)");
                assertEquals("1", queryString(connection, TR_COUNT));
            }
            try (Connection reopened = DriverManager.getConnection(url, credentials(db))) {
                assertEquals("0", queryString(reopened, TR_COUNT));
            }
        } finally {
            Stuntgres.dropCluster(name);
        }
    }

    @Test
    void closeClosesConnections() throws SQLException {
        IsolatedCluster cluster = IsolatedCluster.create("iso");
        Connection connection = cluster.connect();
        try {
            assertFalse(connection.isClosed());
            cluster.close();
            assertTrue(connection.isClosed());
        } finally {
            if (!connection.isClosed()) {
                connection.close();
            }
            Stuntgres.dropCluster(cluster.name());
        }
    }

    @Test
    void foreignConnectionOpen(TestDatabase db) throws SQLException {
        IsolatedCluster cluster = IsolatedCluster.create("iso");
        Connection handed = cluster.connect();
        Connection foreign = null;
        try {
            foreign = DriverManager.getConnection(
                    urlFor(db, cluster.name(), db.name()), credentials(db));
            assertSqlState(PSQLException.class, "55006", cluster::close);
            assertTrue(handed.isClosed());
            foreign.close();
            assertDoesNotThrow(cluster::close);
            assertDoesNotThrow(cluster::close);
        } finally {
            if (!handed.isClosed()) {
                handed.close();
            }
            if (foreign != null && !foreign.isClosed()) {
                foreign.close();
            }
            Stuntgres.dropCluster(cluster.name());
        }
    }

    @Test
    void closeTwice() throws SQLException {
        IsolatedCluster cluster = IsolatedCluster.create("iso");
        try {
            cluster.close();
            assertDoesNotThrow(cluster::close);
        } finally {
            Stuntgres.dropCluster(cluster.name());
        }
    }

    private static Properties credentials(TestDatabase db) {
        Properties info = new Properties();
        info.setProperty("user", db.user());
        info.setProperty("password", db.password());
        return info;
    }

    private static String urlFor(TestDatabase db, String host, String database) {
        String base = db.jdbcUrl();
        int scheme = base.indexOf("://") + 3;
        int port = base.indexOf(':', scheme);
        int path = base.indexOf('/', port);
        return base.substring(0, scheme) + host + base.substring(port, path + 1) + database;
    }
}