package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.sql.Connection;
import java.sql.Date;
import java.sql.Time;
import java.sql.Timestamp;
import java.time.Duration;
import java.time.Instant;
import java.time.LocalDate;
import java.time.LocalDateTime;
import java.time.LocalTime;
import java.time.OffsetDateTime;
import java.time.OffsetTime;
import java.time.ZonedDateTime;
import java.util.Arrays;
import java.util.Calendar;
import java.util.GregorianCalendar;
import java.util.List;
import java.util.Map;
import java.util.TimeZone;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.parallel.Isolated;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
@Isolated("Changes the JVM default time zone")
class GetDateTimeRoundTripTest {
    private static final String DATE_TIME = "get-datetime.tsv";
    private static final String JAVA_TIME = "get-javatime.tsv";

    private static final Map<String, RoundTrip.RowGetter> DATE_TIME_GETTERS = Map.ofEntries(
            Map.entry("getDate", rs -> rs.getDate(1)),
            Map.entry("getDate(cal)", rs -> rs.getDate(1, adelaideCalendar())),
            Map.entry("getTime", rs -> rs.getTime(1)),
            Map.entry("getTime(cal)", rs -> rs.getTime(1, adelaideCalendar())),
            Map.entry("getTimestamp", rs -> rs.getTimestamp(1)),
            Map.entry("getTimestamp(cal)", rs -> rs.getTimestamp(1, adelaideCalendar())),
            Map.entry("getObject(Date)", rs -> rs.getObject(1, Date.class)),
            Map.entry("getObject(Time)", rs -> rs.getObject(1, Time.class)),
            Map.entry("getObject(Timestamp)", rs -> rs.getObject(1, Timestamp.class)),
            Map.entry("getObject(java.util.Date)", rs -> rs.getObject(1, java.util.Date.class)),
            Map.entry("getObject(Calendar)", rs -> rs.getObject(1, Calendar.class)),
            Map.entry("getObject(GregorianCalendar)", rs -> rs.getObject(1, GregorianCalendar.class)));

    // The three unsupported java.time targets share a recorded rejection column.
    private static final Map<String, RoundTrip.RowGetter> JAVA_TIME_GETTERS = Map.of(
            "getObject(LocalDate)", rs -> rs.getObject(1, LocalDate.class),
            "getObject(LocalTime)", rs -> rs.getObject(1, LocalTime.class),
            "getObject(LocalDateTime)", rs -> rs.getObject(1, LocalDateTime.class),
            "getObject(OffsetDateTime)", rs -> rs.getObject(1, OffsetDateTime.class),
            "getObject(OffsetTime)", rs -> rs.getObject(1, OffsetTime.class),
            "getObject(ZonedDateTime)", rs -> rs.getObject(1, ZonedDateTime.class),
            "getObject(Instant)", rs -> rs.getObject(1, Instant.class),
            "getObject(Duration)", rs -> rs.getObject(1, Duration.class));

    @ParameterizedTest(name = "{0}")
    @MethodSource("jvmZones")
    void dateTime(String zone, TestDatabase db) throws Exception {
        check(db, zone, DATE_TIME, DATE_TIME_GETTERS);
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("jvmZones")
    void javaTime(String zone, TestDatabase db) throws Exception {
        check(db, zone, JAVA_TIME, JAVA_TIME_GETTERS);
    }

    @Test
    void getterCoverage() {
        assertCoverage(DATE_TIME, DATE_TIME_GETTERS);
        assertCoverage(JAVA_TIME, JAVA_TIME_GETTERS);
    }

    private static String[] jvmZones() {
        return Matrix.JVM_ZONES;
    }

    private static Calendar adelaideCalendar() {
        return new GregorianCalendar(TimeZone.getTimeZone("Australia/Adelaide"));
    }

    private static void check(TestDatabase db, String zone, String resource,
            Map<String, RoundTrip.RowGetter> getters) throws Exception {
        TimeZone previous = TimeZone.getDefault();
        TimeZone.setDefault(TimeZone.getTimeZone(zone));
        try (Connection connection = db.connect()) {
            RoundTrip.createUserTypes(connection);
            RoundTrip.check(connection, resource, getters);
        } finally {
            TimeZone.setDefault(previous);
        }
    }

    private static void assertCoverage(String resource, Map<String, RoundTrip.RowGetter> getters) {
        List<String> names = Arrays.stream(TestData.header(resource)).skip(3)
                .flatMap(cell -> Arrays.stream(cell.split("\\|"))).sorted().toList();
        assertEquals(names, getters.keySet().stream().sorted().toList(), resource);
    }
}
