package org.stuntgres.xa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.lang.reflect.Modifier;
import java.sql.Connection;
import java.sql.SQLException;
import java.util.List;
import javax.sql.ConnectionEventListener;
import javax.sql.StatementEventListener;
import javax.sql.XAConnection;
import javax.sql.XADataSource;
import javax.transaction.xa.XAException;
import javax.transaction.xa.XAResource;
import javax.transaction.xa.Xid;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGConnection;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.ds.common.BaseDataSource;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

/**
 * The XA data source and the XA members reachable through it (JDBC-FEATURES 1.3, 2.3,
 * 10.4). The surface expectations are pgjdbc 42.7.13's public XA members; this class
 * never runs in reference mode.
 */
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class XaDataSourceTest {
    @Test
    void xaConnection(TestDatabase db) throws Exception {
        PGXADataSource source = configured(db);
        table(db);
        XAConnection xa = source.getXAConnection();
        XAResource resource = xa.getXAResource();
        Xid xid = xid(1);
        try {
            assertSame(xa, resource); // pgjdbc PGXAConnection.java:112-114
            resource.start(xid, XAResource.TMNOFLAGS);
            Connection handle = xa.getConnection();
            try {
                update(handle, "INSERT INTO xa_datasource VALUES (1)");
            } finally {
                handle.close();
            }
            resource.end(xid, XAResource.TMSUCCESS);
            assertEquals(XAResource.XA_OK, resource.prepare(xid));
            resource.commit(xid, false);
            assertEquals("1", cell(db, "SELECT count(*) FROM xa_datasource"));
            assertEquals("0", prepared(db));
        } finally {
            cleanup(db, xa);
        }
    }

    @Test
    void twoResources(TestDatabase db) throws Exception {
        PGXADataSource source = configured(db);
        table(db);
        XAConnection first = null;
        XAConnection second = null;
        Xid a = xid(1);
        Xid b = xid(2);
        try {
            first = source.getXAConnection();
            second = source.getXAConnection();
            XAResource one = first.getXAResource();
            XAResource two = second.getXAResource();
            assertFalse(one.isSameRM(two)); // design 10.3:1095
            prepare(first, a, 1);
            prepare(second, b, 2);
            Xid[] byOne = one.recover(XAResource.TMSTARTRSCAN);
            Xid[] byTwo = two.recover(XAResource.TMSTARTRSCAN);
            assertEquals(2, byOne.length);
            assertEquals(2, byTwo.length);
            assertTrue(contains(byOne, b));
            assertTrue(contains(byTwo, a));
            two.commit(a, false);
            one.commit(b, false);
            assertEquals("2", cell(db, "SELECT count(*) FROM xa_datasource"));
            assertEquals("0", prepared(db));
        } finally {
            cleanup(db, first, second);
        }
    }

    @Test
    void userPassword(TestDatabase db) throws SQLException {
        PGXADataSource source = new PGXADataSource();
        source.setUrl(db.jdbcUrl());
        source.setUser("xa-bean-user");
        source.setPassword("xa-bean-password");
        XAConnection xa = source.getXAConnection(db.user(), db.password());
        try {
            Connection handle = xa.getConnection();
            try {
                assertEquals("1", queryString(handle, "SELECT 1"));
            } finally {
                handle.close();
            }
        } finally {
            xa.close();
        }
        assertEquals("xa-bean-user", source.getUser());
        assertEquals("xa-bean-password", source.getPassword());
    }

    @Test
    void surface() throws Exception {
        assertTrue(Modifier.isPublic(PGXADataSource.class.getModifiers()));
        assertTrue(XADataSource.class.isAssignableFrom(PGXADataSource.class));
        assertTrue(BaseDataSource.class.isAssignableFrom(PGXADataSource.class));
        assertEquals(XAConnection.class,
                PGXADataSource.class.getMethod("getXAConnection").getReturnType());
        assertEquals(XAConnection.class, PGXADataSource.class
                .getMethod("getXAConnection", String.class, String.class).getReturnType());
        assertEquals(String.class,
                PGXADataSource.class.getMethod("getDescription").getReturnType());
        assertEquals(3, PGXADataSource.class.getDeclaredMethods().length);
        assertThrows(NoSuchMethodException.class,
                () -> PGXADataSource.class.getDeclaredMethod("createReference"));
        String description = new PGXADataSource().getDescription();
        assertNotNull(description);
        assertFalse(description.isEmpty());

        assertTrue(Modifier.isPublic(PGXAConnection.class.getModifiers()));
        assertTrue(XAConnection.class.isAssignableFrom(PGXAConnection.class));
        assertTrue(XAResource.class.isAssignableFrom(PGXAConnection.class));
        assertNotNull(PGXAConnection.class.getConstructor(BaseConnection.class));
        assertReturns(PGXAConnection.class, "getConnection", Connection.class);
        assertReturns(PGXAConnection.class, "getXAResource", XAResource.class);
        assertReturns(PGXAConnection.class, "start", void.class, Xid.class, int.class);
        assertReturns(PGXAConnection.class, "end", void.class, Xid.class, int.class);
        assertReturns(PGXAConnection.class, "prepare", int.class, Xid.class);
        assertReturns(PGXAConnection.class, "recover", Xid[].class, int.class);
        assertReturns(PGXAConnection.class, "rollback", void.class, Xid.class);
        assertReturns(PGXAConnection.class, "commit", void.class, Xid.class, boolean.class);
        assertReturns(PGXAConnection.class, "isSameRM", boolean.class, XAResource.class);
        assertReturns(PGXAConnection.class, "forget", void.class, Xid.class);
        assertReturns(PGXAConnection.class, "getTransactionTimeout", int.class);
        assertReturns(PGXAConnection.class, "setTransactionTimeout", boolean.class, int.class);
        assertReturns(PGXAConnection.class, "close", void.class);
        assertReturns(PGXAConnection.class, "addConnectionEventListener", void.class,
                ConnectionEventListener.class);
        assertReturns(PGXAConnection.class, "removeConnectionEventListener", void.class,
                ConnectionEventListener.class);
        assertReturns(PGXAConnection.class, "addStatementEventListener", void.class,
                StatementEventListener.class);
        assertReturns(PGXAConnection.class, "removeStatementEventListener", void.class,
                StatementEventListener.class);

        assertTrue(Modifier.isPublic(PGXAException.class.getModifiers()));
        assertTrue(XAException.class.isAssignableFrom(PGXAException.class));
        assertEquals(0, PGXAException.class.getConstructors().length);
        assertEquals(3, PGXAException.class.getDeclaredConstructors().length);
        assertNotNull(PGXAException.class.getDeclaredConstructor(String.class, int.class));
        assertNotNull(PGXAException.class
                .getDeclaredConstructor(String.class, Throwable.class, int.class));
        assertNotNull(PGXAException.class.getDeclaredConstructor(Throwable.class, int.class));
        assertEquals(0, PGXAException.class.getDeclaredMethods().length);
        assertEquals(int.class, PGXAException.class.getField("errorCode").getType());
    }

    private static Xid xid(int branch) {
        return new RecoveredXid(1, new byte[] {0x67, 0x74, 0x72, 0x69, 0x64},
                new byte[] {(byte) branch});
    }

    private static PGXADataSource configured(TestDatabase db) {
        PGXADataSource source = new PGXADataSource();
        source.setUrl(db.jdbcUrl());
        source.setUser(db.user());
        source.setPassword(db.password());
        return source;
    }

    private static String cell(TestDatabase db, String sql) throws SQLException {
        try (Connection c = db.connect()) {
            return queryString(c, sql);
        }
    }

    private static void table(TestDatabase db) throws SQLException {
        try (Connection c = db.connect()) {
            update(c, "DROP TABLE IF EXISTS xa_datasource",
                    "CREATE TABLE xa_datasource (id integer)");
        }
    }

    private static String prepared(TestDatabase db) throws SQLException {
        return cell(db, "SELECT count(*) FROM pg_catalog.pg_prepared_xacts"
                + " WHERE database = pg_catalog.current_database()");
    }

    private static boolean contains(Xid[] xids, Xid wanted) {
        for (Xid xid : xids) {
            if (xid.equals(wanted)) {
                return true;
            }
        }
        return false;
    }

    private static void assertReturns(Class<?> type, String name, Class<?> result,
            Class<?>... parameters) throws NoSuchMethodException {
        assertEquals(result, type.getMethod(name, parameters).getReturnType());
    }

    private static void prepare(XAConnection connection, Xid xid, int value)
            throws Exception {
        XAResource resource = connection.getXAResource();
        resource.start(xid, XAResource.TMNOFLAGS);
        Connection handle = connection.getConnection();
        try {
            update(handle, "INSERT INTO xa_datasource VALUES (" + value + ")");
        } finally {
            handle.close();
        }
        resource.end(xid, XAResource.TMSUCCESS);
        assertEquals(XAResource.XA_OK, resource.prepare(xid));
    }

    private static void cleanup(TestDatabase db, XAConnection... connections)
            throws SQLException {
        for (XAConnection connection : connections) {
            if (connection != null) {
                connection.close();
            }
        }
        try (Connection c = db.connect()) {
            for (List<String> row : rows(c, "SELECT gid FROM pg_catalog.pg_prepared_xacts"
                    + " WHERE database = pg_catalog.current_database()")) {
                update(c, "ROLLBACK PREPARED " + ((PGConnection) c).escapeLiteral(row.get(0)));
            }
        }
    }
}