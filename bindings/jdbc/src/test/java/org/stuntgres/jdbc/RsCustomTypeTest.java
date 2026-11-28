package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.geometric.PGbox;
import org.stuntgres.geometric.PGpoint;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PGInterval;
import org.stuntgres.util.PGobject;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class RsCustomTypeTest {
    @Test
    void registeredClass(TestDatabase db) throws SQLException {
        Properties registration = new Properties();
        registration.setProperty("datatype.mood", Mood.class.getName());
        try (Connection registered = db.connect(registration);
                Statement stmt = registered.createStatement()) {
            stmt.executeUpdate("CREATE TYPE mood AS ENUM ('ok')");
            try (ResultSet rows = stmt.executeQuery("SELECT 'ok'::mood AS mood, NULL::mood")) {
                assertTrue(rows.next());
                Mood first = assertInstanceOf(Mood.class, rows.getObject(1));
                assertFalse(rows.wasNull());
                Mood second = assertInstanceOf(Mood.class, rows.getObject("mood"));
                assertFalse(rows.wasNull());
                assertNotSame(first, second);
                assertEquals("mood", first.getType());
                assertEquals("ok", first.getValue());
                assertEquals("mood", second.getType());
                assertEquals("ok", second.getValue());
                assertNull(rows.getObject(2));
                assertTrue(rows.wasNull());
            }
            try (Connection plain = db.connect(); Statement other = plain.createStatement();
                    ResultSet rows = other.executeQuery("SELECT 'ok'::mood")) {
                assertTrue(rows.next());
                assertEquals("ok", assertInstanceOf(String.class, rows.getObject(1)));
            }
        }
    }

    @Test
    void builtInValueClasses(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            stmt.executeUpdate("CREATE TYPE rs_pair AS (number int4)");
            try (ResultSet rows = stmt.executeQuery("""
                    SELECT '(1,2)'::point, INTERVAL '2 days', ROW(7)::rs_pair,
                           NULL::int4, NULL::point
                    """)) {
                assertTrue(rows.next());
                PGpoint point = assertInstanceOf(PGpoint.class, rows.getObject(1));
                assertEquals(1.0, point.x);
                assertEquals(2.0, point.y);
                PGInterval interval = assertInstanceOf(PGInterval.class, rows.getObject(2));
                assertEquals(2, interval.getDays());
                PGobject pair = assertInstanceOf(PGobject.class, rows.getObject(3));
                assertEquals(PGobject.class, pair.getClass());
                assertEquals("rs_pair", pair.getType());
                assertEquals("(7)", pair.getValue());

                PGobject nullInt = rows.getObject(4, PGobject.class);
                assertTrue(rows.wasNull());
                assertEquals("int4", assertInstanceOf(PGobject.class, nullInt).getType());
                assertNull(nullInt.getValue());
                PGpoint nullPoint = rows.getObject(5, PGpoint.class);
                assertTrue(rows.wasNull());
                assertEquals("point", assertInstanceOf(PGpoint.class, nullPoint).getType());
                assertNull(nullPoint.getValue());
                assertSqlState(PSQLException.class, "22023", () -> rows.getObject(1, PGbox.class));
            }
        }
    }

    @Test
    void maxFieldSize(TestDatabase db) throws SQLException {
        try (PgConnection conn = (PgConnection) db.connect();
                Statement stmt = conn.createStatement()) {
            PgStatement pgStmt = assertInstanceOf(PgStatement.class, stmt);
            // STMT-03 owns the public setter; exercise the real result's configured limit.
            conn.lock.lock();
            try {
                pgStmt.maxFieldSize = 3;
            } finally {
                conn.lock.unlock();
            }
            try (ResultSet rows = stmt.executeQuery("""
                    SELECT 'abcdef'::text AS letters, '\\x000102ff'::bytea AS payload,
                           123456::int4 AS number, NULL::text AS absent, 'xyz'::text AS exact
                    """)) {
                assertTrue(rows.next());
                assertEquals("abc", rows.getObject("letters"));
                assertArrayEquals(new byte[] {0, 1, 2},
                        assertInstanceOf(byte[].class, rows.getObject("payload")));
                assertEquals(123456, rows.getObject("number"));
                assertEquals("xyz", rows.getObject("exact"));
                assertNull(rows.getObject("absent"));
                assertTrue(rows.wasNull());
            }
        }
    }

    /** The test's mirror for the registered enum type. */
    public static final class Mood extends PGobject {
        private static final long serialVersionUID = 1L;

        /** Creates an unset mood value for the driver's type registry. */
        public Mood() {
        }
    }
}
