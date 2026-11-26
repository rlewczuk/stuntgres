package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.sql.SQLWarning;
import java.sql.Statement;
import java.util.ArrayList;
import java.util.List;
import java.util.Properties;
import java.util.TimeZone;
import java.util.concurrent.FutureTask;
import java.util.concurrent.locks.ReentrantLock;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.Driver;
import org.stuntgres.core.DriverUrl;
import org.stuntgres.pq.ConnStatus;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqCancel;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.testing.Waits;
import org.stuntgres.util.PGmoney;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLWarning;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnCoreTest {
    private static final long WAIT_MILLIS = 10_000;
    private static final String SELECT_ONE = "SELECT 1";

    @Test
    void opensAndCloses(TestDatabase db) throws SQLException, PqException {
        try (PqConnection watcher = PqConnection.connect(db.conninfo());
                PgConnection resource = open(db)) {
            Connection connection = resource;
            assertFalse(connection.isClosed());
            int pid;
            resource.lock.lock();
            try {
                assertEquals(TransactionStatus.IDLE, resource.pq().transactionStatus());
                pid = resource.pq().backendPid();
            } finally {
                resource.lock.unlock();
            }
            assertTrue(pid > 0);
            String activity = "SELECT count(*) FROM pg_stat_activity WHERE pid = " + pid;
            assertEquals("1", scalar(watcher, activity));
            connection.close();
            assertTrue(connection.isClosed());
            connection.close();
            Waits.until(WAIT_MILLIS, "the closed backend to leave pg_stat_activity",
                () -> "0".equals(scalar(watcher, activity)));
        }
    }

    @Test
    void sessionFromTheConnectionString(TestDatabase db) throws SQLException, PqException {
        try (PgConnection connection = open(db)) {
            connection.lock.lock();
            try {
                PqConnection pq = connection.pq();
                assertEquals("UTF8", pq.parameterStatus("client_encoding"));
                String dateStyle = pq.parameterStatus("DateStyle");
                assertNotNull(dateStyle);
                assertTrue(dateStyle.startsWith("ISO"), dateStyle);
                assertEquals(TimeZone.getDefault().getID(), pq.parameterStatus("TimeZone"));
                assertEquals("stuntgres JDBC Driver", pq.parameterStatus("application_name"));
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void closedConnectionRefuses(TestDatabase db) throws SQLException {
        try (PgConnection resource = open(db)) {
            Connection connection = resource;
            connection.close();
            resource.lock.lock();
            try {
                assertClosed(resource::pq);
                assertClosed(resource::checkOpen);
            } finally {
                resource.lock.unlock();
            }
            assertNull(resource.cancelHandle());
            assertClosed(connection::getWarnings);
            assertClosed(connection::clearWarnings);
        }
    }

    @Test
    void warnings(TestDatabase db) throws SQLException {
        try (PgConnection connection = open(db)) {
            assertNull(connection.getWarnings());
            SQLWarning first = new SQLWarning("first");
            SQLWarning second = new SQLWarning("second");
            connection.lock.lock();
            try {
                connection.addWarning(first);
                connection.addWarning(second);
            } finally {
                connection.lock.unlock();
            }
            assertSame(first, connection.getWarnings());
            assertSame(second, first.getNextWarning());
            assertNull(second.getNextWarning());
            connection.clearWarnings();
            assertNull(connection.getWarnings());

            SQLWarning replacement = new SQLWarning("after clear");
            connection.lock.lock();
            try {
                connection.addWarning(replacement);
            } finally {
                connection.lock.unlock();
            }
            assertSame(replacement, connection.getWarnings());
            assertNull(replacement.getNextWarning());
        }
    }

    @Test
    void datatypeProperty(TestDatabase db) throws SQLException, PqException {
        String url = db.jdbcUrl();
        String accepted = "conncore-datatype-accepted";
        try (PqConnection watcher = PqConnection.connect(db.conninfo())) {
            Properties info = datatypeInfo(db, url, accepted, "org.stuntgres.util.PGmoney");
            try (PgConnection connection = new PgConnection(info, url)) {
                connection.lock.lock();
                try {
                    assertSame(PGmoney.class, connection.customTypes.get("mytype"));
                } finally {
                    connection.lock.unlock();
                }
                assertEquals("1", scalar(watcher, markerActivity(accepted)));
            }
            awaitNoMarker(watcher, accepted);

            String wrongType = "conncore-datatype-wrong-type";
            assertRejected("22023", datatypeInfo(db, url, wrongType, "java.lang.String"), url);
            awaitNoMarker(watcher, wrongType);

            String missing = "conncore-datatype-missing";
            Properties absent = datatypeInfo(db, url, missing, "org.stuntgres.jdbc.NoSuchDatatype");
            assertRejected("22023", absent, url);
            awaitNoMarker(watcher, missing);
        }
    }

    @Test
    @Modes(Mode.ORACLE)
    void connectFailureState(TestDatabase db) {
        String url = db.jdbcUrl();
        Properties absentDatabase = parse(db, url, new Properties());
        absentDatabase.setProperty("PGDBNAME", db.name() + "_absent");
        assertConnectFailed("3D000", absentDatabase, url);

        Properties wrongPassword = parse(db, url, new Properties());
        wrongPassword.setProperty("password", db.password() + "-wrong");
        assertConnectFailed("28P01", wrongPassword, url);
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void refusedPort(TestDatabase db) {
        String url = db.jdbcUrl() + "?PGPORT=1";
        assertConnectFailed("08001", parse(db, url, new Properties()), url);
    }

    @Test
    void statementDefaultsSurviveCallerMutation(TestDatabase db) throws SQLException {
        Driver driver = new Driver();
        Properties caller = new Properties();
        caller.setProperty("user", db.user());
        caller.setProperty("password", db.password());
        try (Connection connection = driver.connect(db.jdbcUrl(), caller)) {
            PgConnection owner = assertInstanceOf(PgConnection.class, connection);
            assertFalse(owner.isClosed());
            assertStatementDefaults(owner, 0, 0L);
        }

        caller.setProperty("defaultRowFetchSize", "37");
        caller.setProperty("queryTimeout", "2147483647");
        try (Connection connection = driver.connect(db.jdbcUrl(), caller)) {
            PgConnection owner = assertInstanceOf(PgConnection.class, connection);
            assertFalse(owner.isClosed());
            assertStatementDefaults(owner, 37, 2_147_483_647_000L);

            caller.setProperty("defaultRowFetchSize", "11");
            caller.setProperty("queryTimeout", "3");
            assertOpenStatementFactories(owner);
            assertStatementDefaults(owner, 37, 2_147_483_647_000L);

            caller.setProperty("defaultRowFetchSize", "invalid");
            caller.setProperty("queryTimeout", "invalid");
            assertOpenStatementFactories(owner);
            assertStatementDefaults(owner, 37, 2_147_483_647_000L);
        }
    }

    @Test
    void statementExtensionDefaultsSurviveCallerMutation(TestDatabase db) throws SQLException {
        Driver driver = new Driver();
        Properties caller = new Properties();
        caller.setProperty("user", db.user());
        caller.setProperty("password", db.password());
        try (Connection connection = driver.connect(db.jdbcUrl(), caller)) {
            PgConnection owner = assertInstanceOf(PgConnection.class, connection);
            assertFalse(owner.isClosed());
            assertEquals(5, owner.defaultPrepareThreshold);
            assertFalse(owner.defaultAdaptiveFetch);
        }

        caller.setProperty("prepareThreshold", "11");
        caller.setProperty("adaptiveFetch", "true");
        try (Connection connection = driver.connect(db.jdbcUrl(), caller)) {
            PgConnection owner = assertInstanceOf(PgConnection.class, connection);
            assertFalse(owner.isClosed());
            assertEquals(11, owner.defaultPrepareThreshold);
            assertTrue(owner.defaultAdaptiveFetch);

            caller.setProperty("prepareThreshold", "7");
            caller.setProperty("adaptiveFetch", "false");
            assertEquals("7", owner.info.getProperty("prepareThreshold"));
            assertEquals("false", owner.info.getProperty("adaptiveFetch"));
            assertOpenStatementFactories(owner);
            assertFalse(owner.isClosed());
            assertEquals(11, owner.defaultPrepareThreshold);
            assertTrue(owner.defaultAdaptiveFetch);
        }
    }

    @Test
    void lockIsReentrant(TestDatabase db) throws SQLException {
        try (PgConnection connection = open(db)) {
            assertTrue(connection.logServerErrorDetail());
        }
        String url = db.jdbcUrl();
        Properties defaults = new Properties();
        defaults.setProperty("logServerErrorDetail", "false");
        Properties info = parse(db, url, defaults);
        try (PgConnection connection = new PgConnection(info, url)) {
            assertFalse(connection.logServerErrorDetail());
            ReentrantLock lock = connection.lock;
            assertFalse(lock.isFair());
            lock.lock();
            try {
                lock.lock();
                try {
                    assertEquals(2, lock.getHoldCount());
                    assertSame(info, connection.info);
                    assertSame(url, connection.url);
                    assertTrue(connection.customTypes.isEmpty());
                    assertTrue(connection.columnInfo.isEmpty());
                } finally {
                    lock.unlock();
                }
            } finally {
                lock.unlock();
            }
        }
    }

    @Test
    void drainsNoticesInOrder(TestDatabase db) throws SQLException, PqException {
        try (PgConnection connection = open(db)) {
            List<SQLWarning> secondDrain = new ArrayList<>();
            connection.lock.lock();
            try {
                PqResult result = connection.pq().exec("DO $$ BEGIN "
                    + "RAISE NOTICE 'conncore notice'; RAISE WARNING 'conncore warning'; END $$");
                assertEquals(ExecStatus.COMMAND_OK, result.status(), result::errorMessage);
                connection.drainNotices(connection::addWarning);
                connection.drainNotices(secondDrain::add);
            } finally {
                connection.lock.unlock();
            }
            PSQLWarning notice = assertInstanceOf(PSQLWarning.class, connection.getWarnings());
            assertEquals("00000", notice.getSQLState());
            assertEquals("conncore notice", notice.getServerErrorMessage().getMessage());
            PSQLWarning warning = assertInstanceOf(PSQLWarning.class, notice.getNextWarning());
            assertEquals("01000", warning.getSQLState());
            assertEquals("conncore warning", warning.getServerErrorMessage().getMessage());
            assertNull(warning.getNextWarning());
            assertTrue(secondDrain.isEmpty());
        }
    }

    @Test
    void failureKeepsGoodAndClosesBad(TestDatabase db) throws SQLException, PqException {
        try (PqConnection issuer = PqConnection.connect(db.conninfo());
                PgConnection connection = open(db)) {
            connection.lock.lock();
            try {
                PqConnection pq = connection.pq();
                PqException badArgument = assertThrows(PqException.class,
                    () -> pq.exec(SELECT_ONE + "\0"));
                assertEquals(PqException.BAD_ARGUMENT, badArgument.kind());
                assertMapped(connection, badArgument, "22023");
                assertFalse(connection.isClosed());
                assertEquals("1", scalar(connection.pq(), SELECT_ONE));

                int pid = pq.backendPid();
                assertTrue(pid > 0 && pid != issuer.backendPid());
                assertEquals("t", scalar(issuer, "SELECT pg_terminate_backend(" + pid + ")"));
                try {
                    assertEquals(ExecStatus.FATAL_ERROR, pq.exec(SELECT_ONE).status());
                } catch (PqException failure) {
                    assertEquals(PqException.CALL_FAILED, failure.kind());
                }
                assertEquals(ConnStatus.BAD, pq.status());
                PqException lost = assertThrows(PqException.class, () -> pq.exec(SELECT_ONE));
                assertEquals(PqException.CALL_FAILED, lost.kind());
                assertMapped(connection, lost, "08006");
                assertTrue(connection.isClosed());
                assertNull(connection.cancelHandle());
                assertTrue(pq.isClosed());
                assertMapped(connection, lost, "08006");
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @Test
    void closePublishesBeforeRelease(TestDatabase db) throws Exception {
        PgConnection connection = open(db);
        FutureTask<Void> closing = new FutureTask<>(() -> {
            connection.close();
            return null;
        });
        Thread worker = new Thread(closing, "conncore-close");
        PqConnection pq;
        PqCancel cancel;
        boolean started = false;
        try {
            worker.setDaemon(true);
            connection.lock.lock();
            try {
                pq = connection.pq();
                cancel = connection.cancelHandle();
                assertNotNull(cancel);
                PqResult result = pq.exec("DO $$ BEGIN RAISE NOTICE 'conncore close notice'; END $$");
                assertEquals(ExecStatus.COMMAND_OK, result.status(), result::errorMessage);
                worker.start();
                started = true;
                Waits.until(WAIT_MILLIS, "close to publish while queued for the connection lock",
                    () -> connection.isClosed() && connection.lock.hasQueuedThread(worker));
                assertSame(cancel, connection.cancelHandle());
                assertFalse(pq.isClosed());
                assertClosed(connection::pq);
                assertClosed(connection::checkOpen);

                List<SQLWarning> delivered = new ArrayList<>();
                connection.drainNotices(delivered::add);
                assertEquals(1, delivered.size());
                PSQLWarning notice = assertInstanceOf(PSQLWarning.class, delivered.get(0));
                assertEquals("00000", notice.getSQLState());
                assertEquals("conncore close notice", notice.getServerErrorMessage().getMessage());
                assertNull(notice.getNextWarning());
            } finally {
                connection.lock.unlock();
            }
        } finally {
            if (started) {
                worker.join(WAIT_MILLIS);
                assertFalse(worker.isAlive(), "the close worker did not finish");
                closing.get();
            } else {
                connection.close();
            }
        }
        assertNull(connection.cancelHandle());
        assertTrue(pq.isClosed());
        assertEquals(PqException.CLOSED, assertThrows(PqException.class, cancel::cancel).kind());

        List<SQLWarning> afterRelease = new ArrayList<>();
        connection.lock.lock();
        try {
            assertClosed(() -> connection.drainNotices(afterRelease::add));
            assertTrue(afterRelease.isEmpty());
        } finally {
            connection.lock.unlock();
        }
    }

    private static void assertStatementDefaults(PgConnection owner, int fetchSize,
            long timeoutMillis) {
        assertEquals(fetchSize, owner.defaultRowFetchSize);
        assertEquals(timeoutMillis, owner.defaultQueryTimeoutMillis);
    }

    private static void assertOpenStatementFactories(PgConnection owner) throws SQLException {
        try (Statement statement = owner.createStatement()) {
            assertSame(owner, assertInstanceOf(PgStatement.class, statement).connection);
            assertFalse(statement.isClosed());
            try (PreparedStatement prepared = owner.prepareStatement(SELECT_ONE)) {
                assertSame(owner, assertInstanceOf(PgPreparedStatement.class, prepared).connection);
                assertFalse(prepared.isClosed());
            }
            assertFalse(statement.isClosed());
        }
    }

    private static PgConnection open(TestDatabase db) throws SQLException {
        String url = db.jdbcUrl();
        return new PgConnection(parse(db, url, new Properties()), url);
    }

    private static Properties parse(TestDatabase db, String url, Properties defaults) {
        defaults.setProperty("user", db.user());
        defaults.setProperty("password", db.password());
        Properties info = DriverUrl.parse(url, defaults);
        assertNotNull(info);
        return info;
    }

    private static Properties datatypeInfo(TestDatabase db, String url, String marker,
            String className) {
        Properties defaults = new Properties();
        defaults.setProperty("ApplicationName", marker);
        defaults.setProperty("datatype.mytype", className);
        return parse(db, url, defaults);
    }

    private static PSQLException assertRejected(String state, Properties info, String url) {
        return assertSqlState(PSQLException.class, state, () -> {
            try (PgConnection unexpected = new PgConnection(info, url)) {
                fail(() -> "constructor unexpectedly opened " + unexpected);
            }
        });
    }

    private static void assertConnectFailed(String state, Properties info, String url) {
        PqException cause = assertInstanceOf(PqException.class,
            assertRejected(state, info, url).getCause());
        assertEquals(PqException.CONNECT_FAILED, cause.kind());
    }

    private static void assertClosed(Executable action) {
        assertEquals("This connection has been closed.",
            assertSqlState(PSQLException.class, "08003", action).getMessage());
    }

    private static void assertMapped(PgConnection connection, PqException original, String state) {
        PSQLException mapped = assertSqlState(PSQLException.class, state, () -> {
            throw connection.failure(original);
        });
        assertSame(original, mapped.getCause());
        assertEquals(original.getMessage(), mapped.getMessage());
    }

    private static String markerActivity(String marker) {
        return "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()"
            + " AND application_name = '" + marker + "'";
    }

    private static void awaitNoMarker(PqConnection watcher, String marker) {
        String sql = markerActivity(marker);
        Waits.until(WAIT_MILLIS, "no backend for " + marker, () -> "0".equals(scalar(watcher, sql)));
    }

    private static String scalar(PqConnection connection, String sql) {
        PqResult result;
        try {
            result = connection.exec(sql);
        } catch (PqException failure) {
            throw new AssertionError(sql, failure);
        }
        assertEquals(ExecStatus.TUPLES_OK, result.status(), result::errorMessage);
        assertEquals(1, result.rowCount());
        assertEquals(1, result.columnCount());
        return result.string(0, 0);
    }
}
