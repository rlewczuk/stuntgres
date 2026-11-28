package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.NativeSql;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnTxnStatusTest {
    @Test
    void statusFollowsTheServer(TestDatabase db) throws Exception {
        try (PgConnection connection = (PgConnection) db.connect()) {
            assertStatus(connection, TransactionStatus.IDLE);
            connection.setAutoCommit(false);
            assertStatus(connection, TransactionStatus.IDLE);
            connection.commit();
            connection.rollback();
            assertStatus(connection, TransactionStatus.IDLE);
            assertEquals("1", queryString(connection, "SELECT 1"));
            assertStatus(connection, TransactionStatus.INTRANS);
            assertSqlState("22012", () -> queryString(connection, "SELECT 1/0"));
            assertStatus(connection, TransactionStatus.INERROR);
            connection.rollback();
            assertStatus(connection, TransactionStatus.IDLE);
        }
    }

    @Test
    void singleStatementSendsNoBegin(TestDatabase db) throws Exception {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE txn_vacuum (id int)",
                    "INSERT INTO txn_vacuum VALUES (1)");
            assertStatus(connection, TransactionStatus.IDLE);
            update(connection, "VACUUM txn_vacuum");
            assertStatus(connection, TransactionStatus.IDLE);
        }
    }

    @Test
    void tokenProtocol(TestDatabase db) throws Exception {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                NativeStatement first = NativeSql.parse("SELECT 1",
                        connection.standardConformingStrings(), false, new String[0], true).get(0);
                int token = connection.beginExecute(first, true);
                try {
                    assertEquals(1, token & 1);
                    assertEquals(TransactionStatus.INTRANS, connection.pq().transactionStatus());
                } finally {
                    connection.endExecute(token, false);
                }
                assertEquals(TransactionStatus.IDLE, connection.pq().transactionStatus());
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void sessionRefreshAtTransactionEnd(TestDatabase db) throws Exception {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                localSettingOff(connection);
                connection.commit();
                assertRestored(connection);

                localSettingOff(connection);
                connection.rollback();
                assertRestored(connection);

                localSettingOff(connection);
                connection.setAutoCommit(true);
                assertTrue(connection.getAutoCommit());
                assertRestored(connection);

                localSettingOff(connection);
                assertSqlState("22012", () -> queryString(connection, "SELECT 1/0"));
                connection.commit();
                assertFalse(connection.getAutoCommit());
                assertRestored(connection);
            } finally {
                connection.lock.unlock();
            }
        }
    }

    private static void localSettingOff(PgConnection connection) throws Exception {
        connection.setAutoCommit(false);
        update(connection, "SET LOCAL standard_conforming_strings = off");
        assertEquals("off", connection.pq().parameterStatus("standard_conforming_strings"));
        assertFalse(connection.standardConformingStrings());
    }

    private static void assertRestored(PgConnection connection) throws Exception {
        assertEquals("on", connection.pq().parameterStatus("standard_conforming_strings"));
        assertTrue(connection.standardConformingStrings());
        assertEquals(TransactionStatus.IDLE, connection.pq().transactionStatus());
    }

    private static void assertStatus(PgConnection connection, int expected) throws Exception {
        connection.lock.lock();
        try {
            assertEquals(expected, connection.pq().transactionStatus());
        } finally {
            connection.lock.unlock();
        }
    }
}
