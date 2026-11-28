package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Array;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLTimeoutException;
import java.sql.Statement;
import java.util.Map;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.stuntgres.PGConnection;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.JdbcAsserts;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.testing.Waits;
import org.stuntgres.util.PGobject;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnExtensionsTest {
    @Test
    void unwrap(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PgConnection pg = (PgConnection) connection;
            assertSame(connection, pg.unwrap(PgConnection.class));
            assertSame(connection, pg.unwrap(PGConnection.class));
            assertSame(connection, pg.unwrap(Connection.class));
            assertTrue(pg.isWrapperFor(PgConnection.class));
            assertTrue(pg.isWrapperFor(PGConnection.class));
            assertTrue(pg.isWrapperFor(Connection.class));
            assertFalse(pg.isWrapperFor(String.class));
            SQLException failure = assertThrows(SQLException.class, () -> pg.unwrap(String.class));
            assertEquals("Cannot unwrap to java.lang.String", failure.getMessage());
            assertNull(failure.getSQLState());
        }
    }

    @Test
    void createArrayOfPrimitives(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PgConnection pg = (PgConnection) connection;
            Array array = pg.createArrayOf("int4", new int[] {1, 2});
            try {
                assertArrayEquals(new Integer[] {1, 2}, (Integer[]) array.getArray());
            } finally {
                array.free();
            }
        }
    }

    @Test
    @SuppressWarnings("deprecation")
    void addDataType(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            PgConnection pg = (PgConnection) connection;
            statement.execute("CREATE TYPE conn08_mood AS ENUM ('ok')");
            pg.addDataType("conn08_mood", TestMood.class);
            try (ResultSet rows = statement.executeQuery(
                    "SELECT 'ok'::conn08_mood AS conn08_mood")) {
                assertTrue(rows.next());
                TestMood mood = assertInstanceOf(TestMood.class, rows.getObject(1));
                assertEquals("conn08_mood", mood.getType());
                assertEquals("ok", mood.getValue());
                assertFalse(rows.next());
            }
        }
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement()) {
            PgConnection pg = (PgConnection) connection;
            pg.addDataType("conn08_mood", TestMood.class.getName());
            try (ResultSet rows = statement.executeQuery(
                    "SELECT 'ok'::conn08_mood AS conn08_mood")) {
                assertTrue(rows.next());
                TestMood mood = assertInstanceOf(TestMood.class, rows.getObject(1));
                assertEquals("conn08_mood", mood.getType());
                assertEquals("ok", mood.getValue());
                assertFalse(rows.next());
            }
            assertThrows(RuntimeException.class, () -> pg.addDataType("conn08_mood",
                    "org.stuntgres.jdbc.Conn08MissingType"));
            assertThrows(RuntimeException.class,
                    () -> pg.addDataType("conn08_mood", String.class.getName()));
        }
    }

    @Test
    void backendPid(TestDatabase db) throws SQLException {
        Connection connection = db.connect();
        PgConnection pg = (PgConnection) connection;
        int pid = pg.getBackendPID();
        assertTrue(pid > 0);
        assertEquals(pid, Integer.parseInt(JdbcAsserts.queryString(connection,
                "SELECT pg_backend_pid()")));
        connection.close();
        assertEquals(pid, pg.getBackendPID());
    }

    @Test
    @Timeout(20)
    void cancelQuery(TestDatabase db) throws Exception {
        try (Connection connection = db.connect()) {
            PgConnection pg = (PgConnection) connection;
            SleepTarget run = new SleepTarget(connection);
            Thread worker = new Thread(run, "conn08-cancel");
            worker.setDaemon(true);
            worker.start();
            try {
                Waits.until(10_000, "the sleeping query to be cancelled", () -> {
                    try {
                        pg.cancelQuery();
                    } catch (SQLException problem) {
                        throw new AssertionError(problem);
                    }
                    return run.finished;
                });
                join(worker);
                SQLException failure = assertInstanceOf(SQLException.class, run.failure);
                assertEquals("57014", failure.getSQLState());
                assertFalse(failure instanceof SQLTimeoutException);
                pg.cancelQuery();
            } finally {
                if (worker.isAlive()) {
                    pg.cancelQuery();
                    join(worker);
                }
                if (worker.isAlive()) {
                    pg.abort(Runnable::run);
                    join(worker);
                }
            }
        }
    }

    @Test
    void escape(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PgConnection pg = (PgConnection) connection;
            assertEquals("\"a\"\"b\"", pg.escapeIdentifier("a\"b"));
            assertEquals("'it''s'", pg.escapeLiteral("it's"));
        }
    }

    @Test
    void queryModeAndAutosave(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PgConnection pg = (PgConnection) connection;
            assertEquals(PreferQueryMode.EXTENDED, pg.getPreferQueryMode());
            assertEquals(AutoSave.NEVER, pg.getAutosave());
            try (Statement statement = connection.createStatement()) {
                statement.execute("CREATE TABLE conn08_autosave (id int PRIMARY KEY)");
                pg.setAutosave(AutoSave.ALWAYS);
                connection.setAutoCommit(false);
                statement.execute("INSERT INTO conn08_autosave VALUES (1)");
                assertSqlState("22012", () -> statement.execute("SELECT 1/0"));
                statement.execute("INSERT INTO conn08_autosave VALUES (2)");
                connection.commit();
                try (ResultSet rows = statement.executeQuery(
                        "SELECT id FROM conn08_autosave ORDER BY id")) {
                    assertTrue(rows.next());
                    assertEquals(1, rows.getInt(1));
                    assertTrue(rows.next());
                    assertEquals(2, rows.getInt(1));
                    assertFalse(rows.next());
                }
                assertEquals(AutoSave.ALWAYS, pg.getAutosave());
            }
        }
        Properties properties = new Properties();
        properties.setProperty("preferQueryMode", "simple");
        try (Connection connection = db.connect(properties)) {
            PgConnection pg = (PgConnection) connection;
            assertEquals(PreferQueryMode.SIMPLE, pg.getPreferQueryMode());
        }
    }

    @Test
    void storedSettings(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PgConnection pg = (PgConnection) connection;
            assertEquals(5, pg.getPrepareThreshold());
            assertEquals(0, pg.getDefaultFetchSize());
            assertFalse(pg.getAdaptiveFetch());
            pg.setPrepareThreshold(9);
            assertEquals(9, pg.getPrepareThreshold());
            pg.setAdaptiveFetch(true);
            assertTrue(pg.getAdaptiveFetch());
            pg.setDefaultFetchSize(7);
            assertEquals(7, pg.getDefaultFetchSize());
            assertFetchSize(connection.createStatement(), 7);
            assertFetchSize(connection.createStatement(ResultSet.TYPE_FORWARD_ONLY,
                    ResultSet.CONCUR_READ_ONLY), 7);
            assertFetchSize(connection.createStatement(ResultSet.TYPE_FORWARD_ONLY,
                    ResultSet.CONCUR_READ_ONLY, ResultSet.CLOSE_CURSORS_AT_COMMIT), 7);
            assertFetchSize(connection.prepareStatement("SELECT 1"), 7);
            assertFetchSize(connection.prepareStatement("SELECT 1", ResultSet.TYPE_FORWARD_ONLY,
                    ResultSet.CONCUR_READ_ONLY), 7);
            assertFetchSize(connection.prepareStatement("SELECT 1", ResultSet.TYPE_FORWARD_ONLY,
                    ResultSet.CONCUR_READ_ONLY, ResultSet.CLOSE_CURSORS_AT_COMMIT), 7);
            assertFetchSize(connection.prepareStatement("SELECT 1",
                    Statement.RETURN_GENERATED_KEYS), 7);
            assertFetchSize(connection.prepareStatement("SELECT 1", new int[0]), 7);
            assertFetchSize(connection.prepareStatement("SELECT 1", new String[0]), 7);
            assertSqlState("22023", () -> pg.setDefaultFetchSize(-1));
            assertEquals(7, pg.getDefaultFetchSize());
        }
    }

    @Test
    void parameterStatus(TestDatabase db) throws SQLException {
        Connection connection = db.connect();
        PgConnection pg = (PgConnection) connection;
        assertEquals("UTF8", pg.getParameterStatus("server_encoding"));
        Map<String, String> statuses = pg.getParameterStatuses();
        assertEquals("UTF8", statuses.get("client_encoding"));
        assertNull(pg.getParameterStatus("conn08_unknown"));
        assertThrows(UnsupportedOperationException.class, () -> statuses.put("x", "y"));
        connection.close();
        assertEquals("UTF8", pg.getParameterStatus("server_encoding"));
        assertEquals("UTF8", pg.getParameterStatuses().get("client_encoding"));
    }

    private static void assertFetchSize(Statement statement, int expected) throws SQLException {
        try (Statement owned = statement) {
            assertEquals(expected, owned.getFetchSize());
        }
    }

    private static void join(Thread worker) {
        try {
            worker.join(5_000);
        } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
        }
    }

    private static final class SleepTarget implements Runnable {
        private final Connection connection;
        private volatile boolean finished;
        private volatile Throwable failure;

        SleepTarget(Connection connection) {
            this.connection = connection;
        }

        @Override
        public void run() {
            try (Statement statement = connection.createStatement()) {
                statement.execute("SELECT pg_sleep(30)");
            } catch (Throwable problem) {
                failure = problem;
            } finally {
                try {
                    connection.close();
                } catch (SQLException ignored) {
                    // The worker owns the connection; it is unusable after the cancel.
                } finally {
                    finished = true;
                }
            }
        }
    }

    /** The test's mirror for the registered enum type. */
    public static final class TestMood extends PGobject {
        private static final long serialVersionUID = 1L;

        /** Creates an unset mood value for the driver's type registry. */
        public TestMood() {
        }
    }
}