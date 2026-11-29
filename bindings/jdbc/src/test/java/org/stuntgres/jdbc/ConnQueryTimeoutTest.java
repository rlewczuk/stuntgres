package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;

import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.CallableStatement;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.sql.SQLTimeoutException;
import java.sql.Statement;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.stuntgres.PGConnection;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class ConnQueryTimeoutTest {
    private static final String SLEEP_SQL = "SELECT pg_sleep(5)";
    private static final long LOCAL_BOUND_NANOS = 3_000_000_000L;
    private static final String BACKSTOP_SQL = "SET statement_timeout = '4s'";

    @Test
    void defaultAndPropertyTimeout(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertEquals(0, ((PGConnection) connection).getQueryTimeout());
        }
        Properties properties = new Properties();
        properties.setProperty("queryTimeout", "3");
        try (Connection connection = db.connect(properties)) {
            assertEquals(3, ((PGConnection) connection).getQueryTimeout());
        }
    }

    @Test
    void setGetRejectsNegative(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PGConnection pg = (PGConnection) connection;
            assertEquals(0, pg.getQueryTimeout());
            pg.setQueryTimeout(7);
            assertEquals(7, pg.getQueryTimeout());
            pg.setQueryTimeout(Integer.MAX_VALUE);
            assertEquals(Integer.MAX_VALUE, pg.getQueryTimeout());
            PSQLException error = assertSqlState(PSQLException.class, "22023",
                    () -> pg.setQueryTimeout(-1));
            assertEquals("Invalid value for queryTimeout: -1.", error.getMessage());
            assertEquals(Integer.MAX_VALUE, pg.getQueryTimeout());
            pg.setQueryTimeout(0);
            assertEquals(0, pg.getQueryTimeout());
        }
    }

    @Test
    void statementsCopyTheCurrentTimeout(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement earlier = connection.createStatement()) {
            PGConnection pg = (PGConnection) connection;
            assertEquals(0, earlier.getQueryTimeout());
            pg.setQueryTimeout(2);
            try (Statement plain = connection.createStatement();
                    PreparedStatement prepared = connection.prepareStatement("SELECT 1");
                    CallableStatement callable =
                            connection.prepareCall("{? = call abs(?)}")) {
                assertEquals(2, plain.getQueryTimeout());
                assertEquals(2, prepared.getQueryTimeout());
                assertEquals(2, callable.getQueryTimeout());
                pg.setQueryTimeout(5);
                assertEquals(0, earlier.getQueryTimeout());
                assertEquals(2, plain.getQueryTimeout());
                assertEquals(2, prepared.getQueryTimeout());
                assertEquals(2, callable.getQueryTimeout());
                try (Statement later = connection.createStatement()) {
                    assertEquals(5, later.getQueryTimeout());
                }
            }
        }
    }

    @Test
    @Timeout(20)
    void timeoutCancelsBeforeTheServerBackstop(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement setup = connection.createStatement()) {
            setup.execute(BACKSTOP_SQL);
            PGConnection pg = (PGConnection) connection;
            pg.setQueryTimeout(1);
            try (Statement statement = connection.createStatement()) {
                long started = System.nanoTime();
                SQLException failure = assertSqlState("57014",
                        () -> statement.execute(SLEEP_SQL));
                long elapsed = System.nanoTime() - started;
                assertEquals("PSQLException", failure.getClass().getSimpleName());
                assertFalse(failure instanceof SQLTimeoutException);
                assertTrue(elapsed < LOCAL_BOUND_NANOS,
                        "client cancel returned after the 3 s local bound");
                assertEquals(1, statement.getQueryTimeout());
            }
            assertEquals("1", queryString(connection, "SELECT 1"));
            pg.setQueryTimeout(0);
            try (Statement statement = connection.createStatement()) {
                assertEquals(0, statement.getQueryTimeout());
                statement.execute("SELECT pg_sleep(2)");
            }
            assertEquals("1", queryString(connection, "SELECT 1"));
        }
    }

    @Test
    void mirroredSignatures() throws ReflectiveOperationException {
        for (Class<?> type : new Class<?>[] {PGConnection.class, PgConnection.class}) {
            Method get = type.getMethod("getQueryTimeout");
            assertEquals(int.class, get.getReturnType());
            assertEquals(0, get.getExceptionTypes().length);
            assertTrue(Modifier.isPublic(get.getModifiers()));
            Method set = type.getMethod("setQueryTimeout", int.class);
            assertEquals(void.class, set.getReturnType());
            assertArrayEquals(new Class<?>[] {SQLException.class}, set.getExceptionTypes());
            assertTrue(Modifier.isPublic(set.getModifiers()));
        }
    }
}