package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.Date;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Time;
import java.sql.Timestamp;
import java.time.Instant;
import java.util.Calendar;
import java.util.GregorianCalendar;
import java.util.TimeZone;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class PsDateTimeSettersTest {
    private static final String LEAP_DATE = "2020-02-29";
    private static final String AFTERNOON_TIME = "13:14:15";
    private static final String LEAP_TIMESTAMP = "2020-02-29 13:14:15.123456";
    private static final String ADELAIDE_TIMESTAMP = "2020-02-29 23:44:15.123456";
    private static final int LEAP_TIMESTAMP_NANOS = 123_456_000;

    @Test
    void date(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement =
                        connection.prepareStatement("SELECT CAST(? AS date)")) {
            statement.setDate(1, Date.valueOf(LEAP_DATE));
            try (ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                assertEquals(Date.valueOf(LEAP_DATE), rows.getDate(1));
                assertFalse(rows.wasNull());
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void time(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement =
                        connection.prepareStatement("SELECT CAST(? AS time)")) {
            statement.setTime(1, Time.valueOf(AFTERNOON_TIME));
            try (ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                assertEquals(Time.valueOf(AFTERNOON_TIME), rows.getTime(1));
                assertFalse(rows.wasNull());
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void timestamp(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement =
                        connection.prepareStatement("SELECT CAST(? AS timestamp)")) {
            statement.setTimestamp(1, Timestamp.valueOf(LEAP_TIMESTAMP));
            try (ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                Timestamp actual = rows.getTimestamp(1);
                assertEquals(Timestamp.valueOf(LEAP_TIMESTAMP), actual);
                assertEquals(LEAP_TIMESTAMP_NANOS, actual.getNanos());
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void timestamptz(TestDatabase db) throws SQLException {
        Timestamp timestamp = Timestamp.valueOf(LEAP_TIMESTAMP);
        try (Connection connection = db.connect();
                PreparedStatement statement =
                        connection.prepareStatement("SELECT CAST(? AS timestamptz)")) {
            statement.setTimestamp(1, timestamp);
            try (ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                Timestamp actual = rows.getTimestamp(1);
                assertEquals(timestamp.getTime(), actual.getTime());
                assertEquals(LEAP_TIMESTAMP_NANOS, actual.getNanos());
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void calendar(TestDatabase db) throws SQLException {
        Calendar adelaide = adelaide();
        // 2020-02-28T20:00:00Z is 2020-02-29 06:30 in Adelaide (UTC+10:30, DST).
        Date date = new Date(Instant.parse("2020-02-28T20:00:00Z").toEpochMilli());
        // 1970-01-01T13:14:15Z is 22:44:15 in Adelaide (UTC+09:30 in January 1970).
        Time time = new Time(Instant.parse("1970-01-01T13:14:15Z").toEpochMilli());
        // 2020-02-29T13:14:15.123456Z is 2020-02-29 23:44:15.123456 in Adelaide.
        Timestamp timestamp = Timestamp.from(Instant.parse("2020-02-29T13:14:15.123456Z"));
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement =
                    connection.prepareStatement("SELECT CAST(? AS date)")) {
                statement.setDate(1, date, adelaide);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals(Date.valueOf(LEAP_DATE), rows.getDate(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement =
                    connection.prepareStatement("SELECT CAST(? AS time)")) {
                statement.setTime(1, time, adelaide);
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals(Time.valueOf("22:44:15"), rows.getTime(1));
                    assertFalse(rows.next());
                }
            }
            update(connection, "CREATE TEMP TABLE ps_datetime_setters (ts timestamp)");
            try (PreparedStatement statement = connection.prepareStatement(
                    "INSERT INTO ps_datetime_setters (ts) VALUES (?)")) {
                statement.setTimestamp(1, timestamp, adelaide);
                assertEquals(1, statement.executeUpdate());
            }
            try (PreparedStatement statement = connection.prepareStatement(
                    "SELECT ts::text FROM ps_datetime_setters")) {
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals(ADELAIDE_TIMESTAMP, rows.getString(1));
                    assertFalse(rows.next());
                }
            }
            try (PreparedStatement statement = connection.prepareStatement(
                    "SELECT ts FROM ps_datetime_setters")) {
                try (ResultSet rows = statement.executeQuery()) {
                    assertTrue(rows.next());
                    Timestamp actual = rows.getTimestamp(1);
                    assertEquals(Timestamp.valueOf(ADELAIDE_TIMESTAMP), actual);
                    assertEquals(LEAP_TIMESTAMP_NANOS, actual.getNanos());
                    assertFalse(rows.next());
                }
            }
        }
    }

    @Test
    void typeOfParameter(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            try (PreparedStatement statement =
                    connection.prepareStatement("SELECT pg_typeof(?)::text")) {
                statement.setDate(1, Date.valueOf(LEAP_DATE));
                assertSqlState("42P18", () -> statement.executeQuery());
            }
            try (PreparedStatement statement =
                    connection.prepareStatement("SELECT pg_typeof(?)::text")) {
                statement.setTime(1, Time.valueOf(AFTERNOON_TIME));
                assertSqlState("42P18", () -> statement.executeQuery());
            }
            try (PreparedStatement statement =
                    connection.prepareStatement("SELECT pg_typeof(?)::text")) {
                statement.setTimestamp(1, Timestamp.valueOf(LEAP_TIMESTAMP));
                assertSqlState("42P18", () -> statement.executeQuery());
            }
        }
    }

    @Test
    void nulls(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement =
                        connection.prepareStatement("SELECT CAST(? AS date)")) {
            statement.setDate(1, null);
            try (ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                assertNull(rows.getDate(1));
                assertTrue(rows.wasNull());
                assertFalse(rows.next());
            }
        }
    }

    private static Calendar adelaide() {
        return new GregorianCalendar(TimeZone.getTimeZone("Australia/Adelaide"));
    }
}
