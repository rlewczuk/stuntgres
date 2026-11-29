package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.update;
import static org.stuntgres.testing.Waits.until;

import java.sql.SQLException;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.stuntgres.PGNotification;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

/** Notifications of LISTEN and NOTIFY through {@code PGConnection.getNotifications}. */
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class NotifyTest {
    @Test
    @Timeout(30)
    void selfNotify(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "LISTEN ch", "NOTIFY ch, 'p1'", "NOTIFY ch");
            PGNotification[] notifications = connection.getNotifications();
            assertNotNull(notifications);
            assertEquals(2, notifications.length);
            assertEquals("ch", notifications[0].getName());
            assertEquals(connection.getBackendPID(), notifications[0].getPID());
            assertEquals("p1", notifications[0].getParameter());
            assertEquals("ch", notifications[1].getName());
            assertEquals(connection.getBackendPID(), notifications[1].getPID());
            assertEquals("", notifications[1].getParameter());
        }
    }

    @Test
    @Timeout(30)
    void emptyArray(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            PGNotification[] notifications = connection.getNotifications();
            assertNotNull(notifications);
            assertEquals(0, notifications.length);
        }
    }

    @Test
    @Timeout(30)
    void queueCleared(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "LISTEN ch", "NOTIFY ch, 'once'");
            PGNotification[] first = connection.getNotifications();
            assertNotNull(first);
            assertEquals(1, first.length);
            assertEquals("ch", first[0].getName());
            assertEquals("once", first[0].getParameter());
            PGNotification[] second = connection.getNotifications();
            assertNotNull(second);
            assertEquals(0, second.length);
        }
    }

    @Test
    @Timeout(30)
    void fromOtherConnection(TestDatabase db) throws SQLException {
        try (PgConnection receiver = (PgConnection) db.connect();
                PgConnection sender = (PgConnection) db.connect()) {
            update(receiver, "LISTEN ch2");
            int senderPid = sender.getBackendPID();
            update(sender, "NOTIFY ch2, 'from-sender'");
            PGNotification[] notifications = receiver.getNotifications(10000);
            assertNotNull(notifications);
            assertEquals(1, notifications.length);
            assertEquals("ch2", notifications[0].getName());
            assertEquals(senderPid, notifications[0].getPID());
            assertEquals("from-sender", notifications[0].getParameter());
        }
    }

    @Test
    @Timeout(30)
    void timeoutElapses(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            long start = System.nanoTime();
            PGNotification[] notifications = connection.getNotifications(200);
            long elapsedNanos = System.nanoTime() - start;
            assertNotNull(notifications);
            assertEquals(0, notifications.length);
            assertTrue(elapsedNanos >= 200_000_000L,
                    "getNotifications(200) returned after " + elapsedNanos + " ns");
        }
    }

    @Test
    @Timeout(30)
    void negative(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            long start = System.nanoTime();
            PGNotification[] notifications = connection.getNotifications(-1);
            long elapsedNanos = System.nanoTime() - start;
            assertNotNull(notifications);
            assertEquals(0, notifications.length);
            assertTrue(elapsedNanos < 500_000_000L,
                    "getNotifications(-1) waited " + elapsedNanos + " ns");
        }
    }

    @Test
    @Timeout(30)
    void zeroBlocks(TestDatabase db) throws Exception {
        try (PgConnection receiver = (PgConnection) db.connect();
                PgConnection sender = (PgConnection) db.connect()) {
            update(receiver, "LISTEN ch4");
            AtomicBoolean entered = new AtomicBoolean();
            AtomicReference<PGNotification[]> found = new AtomicReference<>();
            AtomicReference<Throwable> failure = new AtomicReference<>();
            Thread waiter = new Thread(() -> {
                entered.set(true);
                try {
                    found.set(receiver.getNotifications(0));
                } catch (Throwable problem) {
                    failure.set(problem);
                }
            }, "notify-zero");
            waiter.setDaemon(true);
            waiter.start();
            until(10000, "the helper thread to enter getNotifications(0)", entered::get);
            assertTrue(waiter.isAlive(), "getNotifications(0) returned before a notification");
            assertNull(found.get(), "getNotifications(0) returned before a notification");
            assertNull(failure.get(), "getNotifications(0) failed before a notification");
            update(sender, "NOTIFY ch4, 'wake'");
            until(10000, "the zero-timeout call to return", () -> !waiter.isAlive());
            waiter.join(10000);
            assertNull(failure.get(), "getNotifications(0) failed");
            PGNotification[] notifications = found.get();
            assertNotNull(notifications);
            assertEquals(1, notifications.length);
            assertEquals("ch4", notifications[0].getName());
            assertEquals(sender.getBackendPID(), notifications[0].getPID());
            assertEquals("wake", notifications[0].getParameter());
        }
    }

    @Test
    @Timeout(30)
    void closeWhileWaiting(TestDatabase db) throws Exception {
        PgConnection receiver = (PgConnection) db.connect();
        try {
            update(receiver, "LISTEN ch5");
            AtomicBoolean entered = new AtomicBoolean();
            AtomicReference<Throwable> failure = new AtomicReference<>();
            Thread waiter = new Thread(() -> {
                entered.set(true);
                try {
                    receiver.getNotifications(0);
                } catch (Throwable problem) {
                    failure.set(problem);
                }
            }, "notify-close-waiter");
            waiter.setDaemon(true);
            waiter.start();
            until(10000, "the helper thread to enter getNotifications(0)", entered::get);
            assertTrue(waiter.isAlive(), "getNotifications(0) ended before the close");
            receiver.close();
            until(10000, "the closed call to end", () -> !waiter.isAlive());
            waiter.join(10000);
            Throwable thrown = failure.get();
            assertNotNull(thrown, "getNotifications(0) returned after the close");
            assertInstanceOf(SQLException.class, thrown);
            assertSqlState("08003", () -> {
                throw thrown;
            });
        } finally {
            receiver.close();
        }
    }

    @Test
    @Timeout(30)
    void inTransaction(TestDatabase db) throws SQLException {
        try (PgConnection receiver = (PgConnection) db.connect();
                PgConnection sender = (PgConnection) db.connect()) {
            update(receiver, "LISTEN ch3");
            sender.setAutoCommit(false);
            update(sender, "NOTIFY ch3, 'after-commit'");
            PGNotification[] beforeCommit = receiver.getNotifications(300);
            assertNotNull(beforeCommit);
            assertEquals(0, beforeCommit.length);
            sender.commit();
            PGNotification[] afterCommit = receiver.getNotifications(10000);
            assertNotNull(afterCommit);
            assertEquals(1, afterCommit.length);
            assertEquals("ch3", afterCommit[0].getName());
            assertEquals(sender.getBackendPID(), afterCommit[0].getPID());
            assertEquals("after-commit", afterCommit[0].getParameter());
        }
    }

    @Test
    @Timeout(30)
    void closed(TestDatabase db) throws SQLException {
        PgConnection connection = (PgConnection) db.connect();
        connection.close();
        assertSqlState("08003", () -> connection.getNotifications());
        assertSqlState("08003", () -> connection.getNotifications(0));
    }
}