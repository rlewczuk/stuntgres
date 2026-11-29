package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.math.BigDecimal;
import java.sql.Array;
import java.sql.CallableStatement;
import java.sql.Connection;
import java.sql.Date;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Time;
import java.sql.Timestamp;
import java.sql.Types;
import java.util.Calendar;
import java.util.Collections;
import java.util.GregorianCalendar;
import java.util.Map;
import java.util.TimeZone;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class CallObjectGettersTest {
    private static final int LEAP_TIMESTAMP_NANOS = 123_456_000;
    private static final long UTC_DATE_MILLIS = 1_582_934_400_000L;
    private static final long UTC_TIME_MILLIS = 47_655_000L;
    private static final long UTC_TIMESTAMP_MILLIS = 1_582_982_055_123L;
    private static final long PLUS5_DATE_MILLIS = 1_582_916_400_000L;
    private static final long PLUS5_TIME_MILLIS = 29_655_000L;
    private static final long PLUS5_TIMESTAMP_MILLIS = 1_582_964_055_123L;

    private static void ddl(Connection connection, String... statements) throws SQLException {
        for (String sql : statements) {
            try (Statement statement = connection.createStatement()) {
                statement.execute(sql);
            }
        }
    }

    private static Calendar utc() {
        return new GregorianCalendar(TimeZone.getTimeZone("UTC"));
    }

    private static Calendar plusFive() {
        return new GregorianCalendar(TimeZone.getTimeZone("GMT+05:00"));
    }

    @Test
    void dateTime(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call04a_temporal(OUT d date, OUT t time, "
                    + "OUT ts timestamp) LANGUAGE sql AS $$ SELECT DATE '2020-02-29', "
                    + "TIME '13:14:15', TIMESTAMP '2020-02-29 13:14:15.123456' $$");
            try (CallableStatement call =
                    connection.prepareCall("{call call04a_temporal(?, ?, ?)}")) {
                call.registerOutParameter(1, Types.DATE);
                call.registerOutParameter(2, Types.TIME);
                call.registerOutParameter(3, Types.TIMESTAMP);
                assertFalse(call.execute());
                Date date = call.getDate(1);
                assertEquals(Date.valueOf("2020-02-29"), date);
                assertEquals(Date.class, date.getClass());
                Time time = call.getTime(2);
                assertEquals(Time.valueOf("13:14:15"), time);
                assertEquals(Time.class, time.getClass());
                Timestamp timestamp = call.getTimestamp(3);
                assertEquals(Timestamp.valueOf("2020-02-29 13:14:15.123456"), timestamp);
                assertEquals(Timestamp.class, timestamp.getClass());
                assertEquals(LEAP_TIMESTAMP_NANOS, timestamp.getNanos());
                assertFalse(call.wasNull());
            }
        }
    }

    @Test
    void calendar(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call04a_calendar(OUT d date, OUT t time, "
                    + "OUT ts timestamp) LANGUAGE sql AS $$ SELECT DATE '2020-02-29', "
                    + "TIME '13:14:15', TIMESTAMP '2020-02-29 13:14:15.123456' $$");
            try (CallableStatement call =
                    connection.prepareCall("{call call04a_calendar(?, ?, ?)}")) {
                call.registerOutParameter(1, Types.DATE);
                call.registerOutParameter(2, Types.TIME);
                call.registerOutParameter(3, Types.TIMESTAMP);
                assertFalse(call.execute());
                assertEquals(UTC_DATE_MILLIS, call.getDate(1, utc()).getTime());
                assertEquals(PLUS5_DATE_MILLIS, call.getDate(1, plusFive()).getTime());
                assertEquals(UTC_TIME_MILLIS, call.getTime(2, utc()).getTime());
                assertEquals(PLUS5_TIME_MILLIS, call.getTime(2, plusFive()).getTime());
                Timestamp utcTimestamp = call.getTimestamp(3, utc());
                assertEquals(UTC_TIMESTAMP_MILLIS, utcTimestamp.getTime());
                assertEquals(LEAP_TIMESTAMP_NANOS, utcTimestamp.getNanos());
                Timestamp plusTimestamp = call.getTimestamp(3, plusFive());
                assertEquals(PLUS5_TIMESTAMP_MILLIS, plusTimestamp.getTime());
                assertEquals(LEAP_TIMESTAMP_NANOS, plusTimestamp.getNanos());
            }
        }
    }

    @Test
    void getObject(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection,
                    "CREATE FUNCTION call04a_int4() RETURNS int4 "
                            + "LANGUAGE sql AS $$ SELECT 7::int4 $$",
                    "CREATE FUNCTION call04a_text() RETURNS text "
                            + "LANGUAGE sql AS $$ SELECT 'plain'::text $$",
                    "CREATE FUNCTION call04a_numeric() RETURNS numeric "
                            + "LANGUAGE sql AS $$ SELECT 1.25::numeric $$",
                    "CREATE FUNCTION call04a_bool() RETURNS bool "
                            + "LANGUAGE sql AS $$ SELECT true $$",
                    "CREATE FUNCTION call04a_date() RETURNS date "
                            + "LANGUAGE sql AS $$ SELECT DATE '2020-02-29' $$");
            try (CallableStatement call = connection.prepareCall("{? = call call04a_int4()}")) {
                call.registerOutParameter(1, Types.INTEGER);
                assertFalse(call.execute());
                Object value = call.getObject(1);
                assertInstanceOf(Integer.class, value);
                assertEquals(7, value);
            }
            try (CallableStatement call = connection.prepareCall("{? = call call04a_text()}")) {
                call.registerOutParameter(1, Types.VARCHAR);
                assertFalse(call.execute());
                Object value = call.getObject(1);
                assertInstanceOf(String.class, value);
                assertEquals("plain", value);
            }
            try (CallableStatement call =
                    connection.prepareCall("{? = call call04a_numeric()}")) {
                call.registerOutParameter(1, Types.NUMERIC);
                assertFalse(call.execute());
                Object value = call.getObject(1);
                assertInstanceOf(BigDecimal.class, value);
                assertEquals(new BigDecimal("1.25"), value);
            }
            try (CallableStatement call = connection.prepareCall("{? = call call04a_bool()}")) {
                call.registerOutParameter(1, Types.BOOLEAN);
                assertFalse(call.execute());
                Object value = call.getObject(1);
                assertInstanceOf(Boolean.class, value);
                assertEquals(Boolean.TRUE, value);
            }
            try (CallableStatement call = connection.prepareCall("{? = call call04a_date()}")) {
                call.registerOutParameter(1, Types.DATE);
                assertFalse(call.execute());
                Object value = call.getObject(1);
                assertInstanceOf(Date.class, value);
                assertEquals(Date.valueOf("2020-02-29"), value);
            }
        }
    }

    @Test
    void emptyMap(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call04a_map_int4() RETURNS int4 "
                    + "LANGUAGE sql AS $$ SELECT 7::int4 $$");
            try (CallableStatement call =
                    connection.prepareCall("{? = call call04a_map_int4()}")) {
                call.registerOutParameter(1, Types.INTEGER);
                assertFalse(call.execute());
                Object value = call.getObject(1);
                assertEquals(7, value);
                assertEquals(value, call.getObject(1, Collections.emptyMap()));
                assertEquals(value, call.getObject(1, (Map<String, Class<?>>) null));
                assertSqlState("0A000",
                        () -> call.getObject(1, Map.of("unsupported", String.class)));
            }
        }
    }

    @Test
    void classForm(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call04a_class_int4() RETURNS int4 "
                    + "LANGUAGE sql AS $$ SELECT 7::int4 $$");
            try (CallableStatement call =
                    connection.prepareCall("{? = call call04a_class_int4()}")) {
                call.registerOutParameter(1, Types.INTEGER);
                assertFalse(call.execute());
                assertSqlState("22023", () -> call.getObject(1, String.class));
            }
        }
    }

    @Test
    void array(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call04a_array(OUT a int4[]) LANGUAGE sql "
                    + "AS $$ SELECT ARRAY[1, 2] $$");
            try (CallableStatement call = connection.prepareCall("{call call04a_array(?)}")) {
                call.registerOutParameter(1, Types.ARRAY);
                assertFalse(call.execute());
                Array array = call.getArray(1);
                try {
                    assertEquals("int4", array.getBaseTypeName());
                    assertEquals(Types.INTEGER, array.getBaseType());
                    assertArrayEquals(new Integer[] {1, 2},
                            assertInstanceOf(Integer[].class, array.getArray()));
                } finally {
                    array.free();
                }
            }
        }
    }

    @Test
    void wrongGetter(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call04a_wrong_int4() RETURNS int4 "
                    + "LANGUAGE sql AS $$ SELECT 7::int4 $$");
            try (CallableStatement call =
                    connection.prepareCall("{? = call call04a_wrong_int4()}")) {
                assertSqlState("55000", () -> call.getDate(1));
                call.registerOutParameter(1, Types.INTEGER);
                assertSqlState("02000", () -> call.getDate(1));
                assertFalse(call.execute());
                assertSqlState("2200G", () -> call.getDate(1));
            }
        }
    }

    @Test
    void nullValue(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call04a_null_date() RETURNS date "
                    + "LANGUAGE sql AS $$ SELECT NULL::date $$");
            try (CallableStatement call =
                    connection.prepareCall("{? = call call04a_null_date()}")) {
                call.registerOutParameter(1, Types.DATE);
                assertFalse(call.execute());
                assertNull(call.getDate(1));
                assertTrue(call.wasNull());
            }
        }
    }

    @Test
    void sqlXml(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call04a_sqlxml_text() RETURNS text "
                    + "LANGUAGE sql AS $$ SELECT 'x'::text $$");
            try (CallableStatement call =
                    connection.prepareCall("{? = call call04a_sqlxml_text()}")) {
                assertSqlState("55000", () -> call.getSQLXML(1));
            }
            try (CallableStatement call =
                    connection.prepareCall("{? = call call04a_sqlxml_text()}")) {
                call.registerOutParameter(1, Types.VARCHAR);
                assertFalse(call.execute());
                assertSqlState("2200G", () -> call.getSQLXML(1));
            }
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER})
    void getterIndex(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call04a_index_int4() RETURNS int4 "
                    + "LANGUAGE sql AS $$ SELECT 7::int4 $$");
            try (CallableStatement call =
                    connection.prepareCall("{? = call call04a_index_int4()}")) {
                call.registerOutParameter(1, Types.INTEGER);
                assertFalse(call.execute());
                assertSqlState("22023", () -> call.getDate(0));
                assertSqlState("22023", () -> call.getDate(2));
            }
        }
    }
}