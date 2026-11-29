package org.stuntgres.largeobject;

import static java.nio.charset.StandardCharsets.US_ASCII;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

// pgjdbc 42.7.13 against PostgreSQL 18.6, .cswd/tmp/JDBC-LOB-01B-MANAGER/probe.out:
// createOpenDelete: probe createOpenDelete.
// autocommit: probe autocommit.
// modes: probe modes.
// intForms: probe intForms.
// sameManager: probe sameManager, closedConnection, constructorOnClosedConnection.
// rollback: probe rollback.
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class LargeObjectManagerTest {
    @Test
    void createOpenDelete(TestDatabase db) throws SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long oid = manager.createLO();
            assertTrue(oid > 0);
            LargeObject object = manager.open(oid);
            object.write("0123456789".getBytes(US_ASCII));
            object.close();
            connection.commit();
            LargeObject again = manager.open(oid);
            assertArrayEquals("0123456789".getBytes(US_ASCII), again.read(10));
            again.close();
            connection.commit();
            manager.delete(oid);
            connection.commit();
            assertSqlState("42704", () -> manager.open(oid));
            connection.rollback();
            assertSqlState("42704", () -> manager.delete(oid));
            connection.rollback();
        }
    }

    @Test
    @SuppressWarnings("deprecation")
    void autocommit(TestDatabase db) throws SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            LargeObjectManager manager = connection.getLargeObjectAPI();
            assertSqlState("25P01", () -> manager.open(1L));
            assertSqlState("25P01", () -> manager.open(1));
            assertSqlState("25P01", () -> manager.open(1L, false));
            assertSqlState("25P01", () -> manager.open(1, false));
            assertSqlState("25P01", () -> manager.open(1L, LargeObjectManager.READ));
            assertSqlState("25P01", () -> manager.open(1, LargeObjectManager.READ));
            assertSqlState("25P01", () -> manager.open(1L, LargeObjectManager.READ, false));
            assertSqlState("25P01", () -> manager.open(1, LargeObjectManager.READ, false));
            assertSqlState("25P01", () -> manager.createLO());
            assertSqlState("25P01", () -> manager.createLO(LargeObjectManager.READ));
            assertSqlState("25P01", () -> manager.create());
            assertSqlState("25P01", () -> manager.create(LargeObjectManager.READ));

            connection.setAutoCommit(false);
            long oid = manager.createLO();
            long fresh = manager.createLO();
            connection.commit();
            connection.setAutoCommit(true);
            manager.delete(oid);
            manager.unlink(fresh);
            connection.setAutoCommit(false);
            assertSqlState("42704", () -> manager.open(oid));
            connection.rollback();
            assertSqlState("42704", () -> manager.open(fresh));
            connection.rollback();
            connection.setAutoCommit(true);
            assertSqlState("42704", () -> manager.delete(987654321L));
        }
    }

    @Test
    void modes(TestDatabase db) throws SQLException {
        assertEquals(0x00040000, LargeObjectManager.READ);
        assertEquals(0x00020000, LargeObjectManager.WRITE);
        assertEquals(0x00060000, LargeObjectManager.READWRITE);

        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long oid = manager.createLO();
            connection.commit();
            LargeObject readOnly = manager.open(oid, LargeObjectManager.READ);
            assertEquals(0, readOnly.read(1).length);
            assertSqlState("55000", () -> readOnly.write(new byte[] {1, 2}));
            connection.rollback();
            LargeObject both = manager.open(oid);
            both.write(new byte[] {'x'});
            both.close();
            manager.delete(oid);
            connection.commit();
        }
    }

    @Test
    @SuppressWarnings("deprecation")
    void intForms(TestDatabase db) throws SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            int created = manager.create();
            assertTrue(created > 0);
            LargeObject object = manager.open(created);
            object.write("int".getBytes(US_ASCII));
            assertEquals(3L, object.size64());
            object.close();
            connection.commit();
            manager.delete(created);
            connection.commit();
            assertSqlState("42704", () -> manager.open(created));
            connection.rollback();
            long readOnly = manager.createLO(LargeObjectManager.READ);
            LargeObject reader = manager.open(readOnly, LargeObjectManager.READ);
            assertEquals(0, reader.read(1).length);
            reader.close();
            connection.commit();
            manager.unlink(readOnly);
            connection.commit();
            int readOnlyInt = manager.create(LargeObjectManager.READ);
            assertTrue(readOnlyInt > 0);
            LargeObject intModeReader = manager.open(readOnlyInt, LargeObjectManager.READ);
            intModeReader.close();
            manager.delete(readOnlyInt);
            connection.commit();
        }
    }

    @Test
    void sameManager(TestDatabase db) throws SQLException {
        BaseConnection connection = (BaseConnection) db.connect();
        try {
            LargeObjectManager manager = connection.getLargeObjectAPI();
            assertSame(manager, connection.getLargeObjectAPI());
            assertNotNull(new LargeObjectManager(connection));
            connection.close();
            assertSqlState("08003", () -> connection.getLargeObjectAPI());
            assertSqlState("08003", () -> manager.open(1L));
            assertSqlState("08003", () -> manager.createLO());
            assertSqlState("08003", () -> manager.delete(1L));
            assertSqlState("08003", () -> new LargeObjectManager(connection));
        } finally {
            connection.close();
        }
    }

    @Test
    void rollback(TestDatabase db) throws SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long oid = manager.createLO();
            assertTrue(oid > 0);
            connection.rollback();
            assertSqlState("42704", () -> manager.open(oid));
            connection.rollback();
        }
    }
}
