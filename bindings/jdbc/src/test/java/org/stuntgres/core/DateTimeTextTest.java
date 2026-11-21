package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertThrows;

import java.sql.SQLException;
import java.util.TimeZone;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

@UnitTest
class DateTimeTextTest {
    @Test void parse() throws SQLException {
        assertTimestamp(DateTimeText.parse("2020-01-02 10:11:12.5+05:30"));
        assertFields(DateTimeText.parse("0044-03-15 BC"),
                new boolean[] {true, false, false, true}, new int[] {44, 3, 15, 0, 0, 0, 0}, "Z");
        assertFields(DateTimeText.parse("10:11:12.123456-08"),
                new boolean[] {false, true, true, false},
                new int[] {1970, 1, 1, 10, 11, 12, 123456000}, "-08:00");
        DateTimeText historical = DateTimeText.parse("1900-01-01 00:00:00-04:56:02");
        assertEquals("-04:56:02", historical.offset.getId());
        assertEquals(-17762, historical.offset.getTotalSeconds());
        assertFields(DateTimeText.parse("2020-01-02 10:11:12 AD"),
                new boolean[] {true, true, false, false},
                new int[] {2020, 1, 2, 10, 11, 12, 0}, "Z");
        assertFields(DateTimeText.parse("2020-13-45"),
                new boolean[] {true, false, false, false},
                new int[] {2020, 13, 45, 0, 0, 0, 0}, "Z");
    }

    @Test void errors() {
        for (String text : new String[] {"", "abc", "2020-01-02x", "10:11", "2020-01",
                "10:11:12+19", "2020-01-02 10:11:12 XY"}) {
            PSQLException error = assertThrows(PSQLException.class, () -> DateTimeText.parse(text));
            assertEquals(PSQLException.class, error.getClass());
            assertEquals("22007", error.getSQLState());
            assertEquals("Cannot read the value \"" + text + "\" as a date, time or timestamp.",
                    error.getMessage());
        }
    }

    @Test void millis() throws SQLException {
        assertMillis("2020-01-02 10:11:12", "UTC", true, 1577959872000L);
        assertMillis("2020-01-02 10:11:12", "Europe/Warsaw", true, 1577956272000L);
        for (String zone : new String[] {"UTC", "Europe/Warsaw", "America/New_York"}) {
            assertMillis("2020-01-02 10:11:12+05:30", zone, true, 1577940072000L);
        }
        assertMillis("10:11:12", "UTC", false, 36672000L);
    }

    @Test void append() {
        StringBuilder out = new StringBuilder();
        DateTimeText.appendDate(out, 44, 3, 15);
        assertEquals("0044-03-15", out.toString());
        out.setLength(0);
        DateTimeText.appendDate(out, 10000, 1, 1);
        assertEquals("10000-01-01", out.toString());
        int[] nanos = {0, 123456000, 500000000, 999};
        String[] times = {"01:02:03", "01:02:03.123456", "01:02:03.5", "01:02:03"};
        for (int i = 0; i < nanos.length; i++) {
            out.setLength(0);
            DateTimeText.appendTime(out, 1, 2, 3, nanos[i]);
            assertEquals(times[i], out.toString());
        }
        int[] seconds = {0, 19800, -17762, -3600};
        String[] offsets = {"+00", "+05:30", "-04:56:02", "-01"};
        for (int i = 0; i < seconds.length; i++) {
            out.setLength(0);
            DateTimeText.appendOffset(out, seconds[i]);
            assertEquals(offsets[i], out.toString());
        }
    }
    @Test void constants() {
        assertEquals(9223372036825200000L, DateTimeText.POSITIVE_INFINITY);
        assertEquals(-9223372036832400000L, DateTimeText.NEGATIVE_INFINITY);
        assertEquals(185543533774800000L, DateTimeText.POSITIVE_SMALLER_INFINITY);
    }
    @Test void calendarBoundaries() throws SQLException {
        // Recorded pgjdbc ResultSet.getTimestamp: values.tsv ids / draft get-datetime.tsv rows.
        // UTC: date-005/290, date-012/302, text-086/222; Europe/Warsaw: timestamp-013/389,
        // timestamp-014/391. ResultSet.getTime, UTC: text-087/224, time-004/332.
        assertMillis("0044-03-15 BC", "UTC", true, -63517996800000L);
        assertMillis("1582-10-10", "UTC", true, -12218860800000L);
        DateTimeText unnormalized = DateTimeText.parse("2020-13-45");
        assertEquals(1613260800000L, unnormalized.millis(TimeZone.getTimeZone("UTC"), true));
        assertEquals(13, unnormalized.month);
        assertEquals(45, unnormalized.day);
        assertMillis("25:61:61", "UTC", false, 93721000L);
        assertMillis("24:00:00", "UTC", false, 86400000L);
        assertMillis("2021-03-28 02:30:00", "Europe/Warsaw", true, 1616895000000L);
        assertMillis("2021-10-31 02:30:00", "Europe/Warsaw", true, 1635643800000L);
        assertMillis("0044-03-15 BC", "UTC", false, 0L);
    }
    @Test void precisionAndZones() throws SQLException {
        // pgjdbc ResultSet.getTimestamp, UTC, text-064: values.tsv / draft get-datetime.tsv:199.
        DateTimeText fields = DateTimeText.parse("10:11:12.123456789");
        assertEquals(123456789, fields.nanos);
        TimeZone utc = TimeZone.getTimeZone("UTC");
        assertEquals(36672000L, fields.millis(utc, false));
        StringBuilder out = new StringBuilder();
        DateTimeText.appendTime(out, fields.hour, fields.minute, fields.second, fields.nanos);
        assertEquals("10:11:12.123456", out.toString());
        assertEquals(utc, fields.zone(utc));
        assertEquals(-17762000, DateTimeText.parse("1900-01-01 00:00:00-04:56:02")
                .zone(utc).getRawOffset());
        assertEquals(19800000, DateTimeText.parse("2020-01-02 10:11:12.5+05:30")
                .zone(utc).getRawOffset());
    }

    @Test void retainedOwnership() throws SQLException {
        DateTimeText saved = DateTimeText.parse("2020-01-02 10:11:12.5+05:30");
        assertNotSame(saved, DateTimeText.parse("0044-03-15 BC"));
        assertThrows(PSQLException.class, () -> DateTimeText.parse("10:11"));
        assertTimestamp(saved);
    }

    @Test void featureSmoke() throws SQLException {
        DateTimeText fields = DateTimeText.parse("2020-01-02 10:11:12.5+05:30");
        assertTimestamp(fields);
        assertEquals(1577940072000L, fields.millis(TimeZone.getTimeZone("Europe/Warsaw"), true));
        StringBuilder out = new StringBuilder();
        DateTimeText.appendDate(out, fields.year, fields.month, fields.day);
        out.append(' ');
        DateTimeText.appendTime(out, fields.hour, fields.minute, fields.second, fields.nanos);
        DateTimeText.appendOffset(out, fields.offset.getTotalSeconds());
        assertEquals("2020-01-02 10:11:12.5+05:30", out.toString());
        assertTimestamp(fields);
    }
    private static void assertTimestamp(DateTimeText fields) {
        assertFields(fields, new boolean[] {true, true, true, false},
                new int[] {2020, 1, 2, 10, 11, 12, 500000000}, "+05:30");
    }
    private static void assertFields(DateTimeText fields, boolean[] flags, int[] numbers,
            String offset) {
        assertArrayEquals(flags, new boolean[] {
                fields.hasDate, fields.hasTime, fields.hasOffset, fields.beforeChrist});
        assertArrayEquals(numbers, new int[] {fields.year, fields.month, fields.day,
                fields.hour, fields.minute, fields.second, fields.nanos});
        assertEquals(offset, fields.offset.getId());
    }
    private static void assertMillis(String text, String zone, boolean withDate, long expected)
            throws SQLException {
        DateTimeText fields = DateTimeText.parse(text);
        assertEquals(expected, fields.millis(TimeZone.getTimeZone(zone), withDate),
                text + " / " + zone);
    }
}
