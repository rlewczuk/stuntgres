package org.stuntgres.ds;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.queryString;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.ObjectInputStream;
import java.io.ObjectOutputStream;
import java.sql.Connection;
import java.sql.SQLException;
import javax.sql.PooledConnection;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

/**
 * The pooled data source and the handles it creates (JDBC-FEATURES 9.2, part POOL-03).
 * The autocommit expectations were recorded with pgjdbc 42.7.13 in
 * {@code probe/pgjdbc-ds-probe.txt} and {@code probe/pgjdbc-probe.txt}; this class
 * never runs in reference mode.
 */
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnectionPoolDataSourceTest {
    @Test
    void pooled(TestDatabase db) throws SQLException {
        PGConnectionPoolDataSource source = configured(db);
        PooledConnection pooled = source.getPooledConnection();
        try {
            assertSelectOne(pooled);
        } finally {
            pooled.close();
        }
    }

    @Test
    void defaultAutoCommit(TestDatabase db) throws SQLException {
        PGConnectionPoolDataSource source = configured(db);
        assertTrue(source.isDefaultAutoCommit());

        PooledConnection pooled = source.getPooledConnection();
        try {
            assertHandleAutoCommit(pooled, true);
        } finally {
            pooled.close();
        }

        source.setDefaultAutoCommit(false);
        assertFalse(source.isDefaultAutoCommit());

        pooled = source.getPooledConnection();
        try {
            assertHandleAutoCommit(pooled, false);
        } finally {
            pooled.close();
        }
    }

    @Test
    void userPassword(TestDatabase db) throws SQLException {
        PGConnectionPoolDataSource source = new PGConnectionPoolDataSource();
        source.setUrl(db.jdbcUrl());
        source.setUser("pool-bean-user");
        source.setPassword("pool-bean-password");

        PooledConnection pooled = source.getPooledConnection(db.user(), db.password());
        try {
            assertSelectOne(pooled);
        } finally {
            pooled.close();
        }

        assertEquals("pool-bean-user", source.getUser());
        assertEquals("pool-bean-password", source.getPassword());
    }

    @Test
    void serializable(TestDatabase db) throws IOException, ClassNotFoundException {
        PGConnectionPoolDataSource source = configured(db);
        source.setDefaultAutoCommit(false);

        PGConnectionPoolDataSource restored = serializedCopy(source);

        assertEquals(db.jdbcUrl(), restored.getUrl());
        assertFalse(restored.isDefaultAutoCommit());
    }

    @Test
    void description(TestDatabase db) {
        String description = new PGConnectionPoolDataSource().getDescription();
        assertNotNull(description);
        assertFalse(description.isEmpty());
    }

    private static PGConnectionPoolDataSource configured(TestDatabase db) {
        PGConnectionPoolDataSource source = new PGConnectionPoolDataSource();
        source.setUrl(db.jdbcUrl());
        source.setUser(db.user());
        source.setPassword(db.password());
        return source;
    }

    private static void assertSelectOne(PooledConnection pooled) throws SQLException {
        Connection handle = pooled.getConnection();
        try {
            assertEquals("1", queryString(handle, "SELECT 1"));
        } finally {
            handle.close();
        }
    }

    private static void assertHandleAutoCommit(PooledConnection pooled, boolean expected)
            throws SQLException {
        Connection handle = pooled.getConnection();
        try {
            if (expected) {
                assertTrue(handle.getAutoCommit());
            } else {
                assertFalse(handle.getAutoCommit());
            }
        } finally {
            handle.close();
        }
    }

    private static PGConnectionPoolDataSource serializedCopy(
            PGConnectionPoolDataSource source) throws IOException, ClassNotFoundException {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(source);
        }
        try (ObjectInputStream in = new ObjectInputStream(
                new ByteArrayInputStream(bytes.toByteArray()))) {
            return (PGConnectionPoolDataSource) in.readObject();
        }
    }
}