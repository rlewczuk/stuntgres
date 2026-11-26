package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.Date;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Time;
import java.sql.Timestamp;
import java.util.Calendar;
import java.util.GregorianCalendar;
import java.util.TimeZone;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@ReferenceToo
class RsDateTimeGettersTest {
    private static final String LEAP_DATE = "2020-02-29";
    private static final String AFTERNOON_TIME = "13:14:15";
    private static final String LEAP_TIMESTAMP = "2020-02-29 13:14:15.123456";
    private static final String TEMPORAL_ROW = """
            SELECT DATE '2020-02-29' AS d, TIME '13:14:15' AS t,
                   TIMESTAMP '2020-02-29 13:14:15.123456' AS ts
            """;
    private static final long ADELAIDE_DATE_MILLIS = 1_582_896_600_000L;
    private static final long ADELAIDE_TIME_MILLIS = 13_455_000L;
    private static final long ADELAIDE_TIMESTAMP_MILLIS = 1_582_944_255_123L;
    private static final int LEAP_TIMESTAMP_NANOS = 123_456_000;

    @Test
    void date(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT DATE '2020-02-29'")) {
            assertTrue(rows.next());
            assertEquals(Date.valueOf(LEAP_DATE), rows.getDate(1));
            assertFalse(rows.wasNull());
        }
    }

    @Test
    void time(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT TIME '13:14:15'")) {
            assertTrue(rows.next());
            assertEquals(Time.valueOf(AFTERNOON_TIME), rows.getTime(1));
            assertFalse(rows.wasNull());
        }
    }

    @Test
    void timestamp(TestDatabase db) throws SQLException {
        String sql = "SELECT TIMESTAMP '2020-02-29 13:14:15.123456'";
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(sql)) {
            assertTrue(rows.next());
            Timestamp actual = rows.getTimestamp(1);
            assertEquals(Timestamp.valueOf(LEAP_TIMESTAMP), actual);
            assertEquals(LEAP_TIMESTAMP_NANOS, actual.getNanos());
        }
    }

    @Test
    void timestamptz(TestDatabase db) throws SQLException {
        String sql = "SELECT TIMESTAMPTZ '2020-02-29 13:14:15+00'";
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(sql)) {
            assertTrue(rows.next());
            assertEquals(1_582_982_055_000L, rows.getTimestamp(1).getTime());
            assertEquals(1_582_982_055_000L, rows.getTimestamp(1, adelaide()).getTime());
        }
    }

    @Test
    void calendar(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(TEMPORAL_ROW)) {
            assertTrue(rows.next());
            assertEquals(ADELAIDE_DATE_MILLIS, rows.getDate(1, adelaide()).getTime());
            assertEquals(ADELAIDE_TIME_MILLIS, rows.getTime(2, adelaide()).getTime());
            assertTimestamp(ADELAIDE_TIMESTAMP_MILLIS, LEAP_TIMESTAMP_NANOS,
                    rows.getTimestamp(3, adelaide()));
        }
    }

    @Test
    void fractionalTimeWithOffset(TestDatabase db) throws SQLException {
        String sql = "SELECT TIMETZ '12:34:56.789123+05:30' AS zoned_time";
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(sql)) {
            assertTrue(rows.next());
            assertEquals(25_496_789L, rows.getTime(1).getTime());
            assertEquals(25_496_789L, rows.getTime(1, adelaide()).getTime());
            assertTimestamp(25_496_789L, 789_123_000, rows.getTimestamp(1));
        }
    }

    @Test
    void infinity(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 'infinity'::timestamp")) {
            assertTrue(rows.next());
            assertEquals(9_223_372_036_825_200_000L, rows.getTimestamp(1).getTime());
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void wrongText(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 'x'::text")) {
            assertTrue(rows.next());
            // TYPES decision 2 requires a checked conversion error for malformed date text.
            assertSqlState(PSQLException.class, "22007", () -> rows.getDate(1));
        }
    }

    @Test
    void nullValues(TestDatabase db) throws SQLException {
        String sql = """
                SELECT NULL::date AS d, NULL::time AS t, NULL::timestamp AS ts,
                       DATE '2020-02-29' AS present_date
                """;
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(sql)) {
            assertTrue(rows.next());
            Calendar cal = adelaide();
            assertPresentDate(rows);
            assertNullThenPresent(rows, rows.getDate(1));
            assertNullThenPresent(rows, rows.getDate("d"));
            assertNullThenPresent(rows, rows.getDate(1, cal));
            assertNullThenPresent(rows, rows.getDate("d", cal));
            assertNullThenPresent(rows, rows.getTime(2));
            assertNullThenPresent(rows, rows.getTime("t"));
            assertNullThenPresent(rows, rows.getTime(2, cal));
            assertNullThenPresent(rows, rows.getTime("t", cal));
            assertNullThenPresent(rows, rows.getTimestamp(3));
            assertNullThenPresent(rows, rows.getTimestamp("ts"));
            assertNullThenPresent(rows, rows.getTimestamp(3, cal));
            assertNullThenPresent(rows, rows.getTimestamp("ts", cal));
        }
    }

    @Test
    void byLabel(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(TEMPORAL_ROW)) {
            assertTrue(rows.next());
            Date date = Date.valueOf(LEAP_DATE);
            Time time = Time.valueOf(AFTERNOON_TIME);
            Timestamp timestamp = Timestamp.valueOf(LEAP_TIMESTAMP);
            assertEquals(date, rows.getDate("d"));
            assertEquals(time, rows.getTime("t"));
            assertEquals(timestamp, rows.getTimestamp("ts"));
            assertEquals(ADELAIDE_DATE_MILLIS, rows.getDate("d", adelaide()).getTime());
            assertEquals(ADELAIDE_TIME_MILLIS, rows.getTime("t", adelaide()).getTime());
            assertTimestamp(ADELAIDE_TIMESTAMP_MILLIS, LEAP_TIMESTAMP_NANOS,
                    rows.getTimestamp("ts", adelaide()));

            assertEquals(date, rows.getDate(1, null));
            assertEquals(date, rows.getDate("d", null));
            assertEquals(time, rows.getTime(2, null));
            assertEquals(time, rows.getTime("t", null));
            assertEquals(timestamp, rows.getTimestamp(3, null));
            assertEquals(timestamp, rows.getTimestamp("ts", null));
        }
    }

    @Test
    void closed(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            ResultSet rows = stmt.executeQuery(TEMPORAL_ROW);
            try (rows) {
                assertTrue(rows.next());
                rows.close();
                assertGetterError("55000", () -> rows.getDate(1));
                assertGetterError("55000", () -> rows.getTime("t"));
                assertGetterError("55000", () -> rows.getTimestamp(3, adelaide()));
                assertGetterError("55000", () -> rows.getDate("d", adelaide()));
            }
        }
    }

    @Test
    void cursorAndColumnErrors(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT NULL::timestamp AS ts")) {
            assertGetterError("24000", () -> rows.getTimestamp(1));
            assertGetterError("24000", () -> rows.getTimestamp(2));
            assertGetterError("24000", () -> rows.getTimestamp("ts"));
            assertGetterError("42703", () -> rows.getTimestamp("missing"));
            assertTrue(rows.next());
            assertNull(rows.getTimestamp(1));
            assertTrue(rows.wasNull());
            assertGetterError("22023", () -> rows.getTimestamp(0));
            assertTrue(rows.wasNull());
            assertGetterError("22023", () -> rows.getTimestamp(2, adelaide()));
            assertTrue(rows.wasNull());
            assertGetterError("42703", () -> rows.getTimestamp("missing", adelaide()));
            assertTrue(rows.wasNull());
            assertFalse(rows.next());
            assertGetterError("24000", () -> rows.getTimestamp(1));
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void calendarUnchanged(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(TEMPORAL_ROW)) {
            assertTrue(rows.next());
            Calendar cal = adelaide();
            cal.setTimeInMillis(123_456_789L);
            Calendar before = (Calendar) cal.clone();
            // TYPES decision 7 applies even to short DATE text, which needs scratch fields.
            assertEquals(ADELAIDE_DATE_MILLIS, rows.getDate(1, cal).getTime());
            assertEquals(before, cal);
            assertEquals(ADELAIDE_TIME_MILLIS, rows.getTime(2, cal).getTime());
            assertEquals(before, cal);
            assertTimestamp(ADELAIDE_TIMESTAMP_MILLIS, LEAP_TIMESTAMP_NANOS,
                    rows.getTimestamp(3, cal));
            assertEquals(before, cal);
        }
    }

    private static Calendar adelaide() {
        return new GregorianCalendar(TimeZone.getTimeZone("Australia/Adelaide"));
    }

    private static void assertTimestamp(long millis, int nanos, Timestamp actual) {
        assertEquals(millis, actual.getTime());
        assertEquals(nanos, actual.getNanos());
    }

    private static void assertNullThenPresent(ResultSet rows, Object value) throws SQLException {
        assertNull(value);
        assertTrue(rows.wasNull());
        assertPresentDate(rows);
    }

    private static void assertPresentDate(ResultSet rows) throws SQLException {
        assertEquals(Date.valueOf(LEAP_DATE), rows.getDate("present_date"));
        assertFalse(rows.wasNull());
    }

    private static void assertGetterError(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}
