package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;

import java.nio.charset.StandardCharsets;
import java.sql.Date;
import java.sql.Time;
import java.sql.Timestamp;
import java.time.LocalDate;
import java.time.LocalDateTime;
import java.time.LocalTime;
import java.time.OffsetDateTime;
import java.time.OffsetTime;
import java.util.Calendar;
import java.util.GregorianCalendar;
import java.util.Locale;
import java.util.TimeZone;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PGTime;
import org.stuntgres.util.PGTimestamp;

@UnitTest
class DateTimeSettersTest {
    // JDBC-TYPES §§8.4–8.5, 11 and set.tsv: pgjdbc 42.7.13 / PostgreSQL 18.6.
    // Recorded calls: PreparedStatement.setDate/setTime/setTimestamp and setObject(java.time).
    // Threshold neighbors and Calendar/ownership witnesses enforce the explicit design rules.
    @Test
    void timestamps() {
        ConversionContext utc = context("UTC");
        ConversionContext warsaw = context("Europe/Warsaw");
        Calendar adelaide = calendar("Australia/Adelaide");
        Timestamp value = new Timestamp(1577960000123L);
        assertParam(0, "2020-01-02 10:13:20.123+00",
                DateTimeSetters.setTimestamp(value, null, utc));
        assertParam(0, "2020-01-02 11:13:20.123+01",
                DateTimeSetters.setTimestamp(value, null, warsaw));
        assertParam(0, "2020-01-02 20:43:20.123+10:30",
                DateTimeSetters.setTimestamp(value, adelaide, utc));

        PGTimestamp withoutOwn = new PGTimestamp(1577960000123L);
        assertParam(1114, "2020-01-02 10:13:20.123+00",
                DateTimeSetters.setTimestamp(withoutOwn, null, utc));
        assertParam(1114, "2020-01-02 11:13:20.123+01",
                DateTimeSetters.setTimestamp(withoutOwn, null, warsaw));
        assertParam(1114, "2020-01-02 20:43:20.123+10:30",
                DateTimeSetters.setTimestamp(withoutOwn, adelaide, utc));
        assertNull(withoutOwn.getCalendar());
        PGTimestamp withOwn = new PGTimestamp(1577960000123L, adelaide);
        Calendar[] arguments = {null, calendar("UTC"), calendar("Europe/Warsaw"), adelaide};
        for (Calendar argument : arguments) {
            assertParam(1184, "2020-01-02 20:43:20.123+10:30",
                    DateTimeSetters.setTimestamp(withOwn, argument, utc));
        }

        Timestamp rounded = timestamp(123456789);
        long originalMillis = rounded.getTime();
        assertParam(0, "2020-01-02 10:11:12.123457+00",
                DateTimeSetters.setTimestamp(rounded, null, utc));
        assertEquals(originalMillis, rounded.getTime());
        assertEquals(123456789, rounded.getNanos());
        Timestamp carry = timestamp(999999500);
        long carryMillis = carry.getTime();
        assertParam(0, "2020-01-02 10:11:13+00",
                DateTimeSetters.setTimestamp(carry, null, utc));
        assertEquals(carryMillis, carry.getTime());
        assertEquals(999999500, carry.getNanos());
        assertParam(0, "0044-03-17 01:00:00+01 BC",
                DateTimeSetters.setTimestamp(new Timestamp(-63517824000000L), null, warsaw));

        long[] infinities = {9223372036825200000L, -9223372036832400000L};
        String[] texts = {"infinity", "-infinity"};
        for (int i = 0; i < infinities.length; i++) {
            for (Calendar argument : arguments) {
                assertParam(0, texts[i], DateTimeSetters.setTimestamp(
                        new Timestamp(infinities[i]), argument, utc));
                assertParam(1114, texts[i], DateTimeSetters.setTimestamp(
                        new PGTimestamp(infinities[i]), argument, utc));
                assertParam(1184, texts[i], DateTimeSetters.setTimestamp(
                        new PGTimestamp(infinities[i], adelaide), argument, warsaw));
            }
        }
        assertParam(0, null, DateTimeSetters.setTimestamp(null, null, utc));
        assertParam(0, null, DateTimeSetters.setTimestamp(null, adelaide, warsaw));
    }

    @Test
    void dates() {
        ConversionContext utc = context("UTC");
        ConversionContext warsaw = context("Europe/Warsaw");
        Calendar adelaide = calendar("Australia/Adelaide");
        Date value = new Date(1577960000123L);
        assertParam(0, "2020-01-02 +00", DateTimeSetters.setDate(value, null, utc));
        assertParam(0, "2020-01-02 +01", DateTimeSetters.setDate(value, null, warsaw));
        assertParam(0, "2020-01-02 +10:30", DateTimeSetters.setDate(value, adelaide, utc));
        assertParam(0, "1970-01-01 +01",
                DateTimeSetters.setDate(new Date(0), null, warsaw));
        assertParam(0, "292269055-12-02 BC +01",
                DateTimeSetters.setDate(new Date(Long.MIN_VALUE), null, warsaw));
        assertParam(0, "0044-03-17 BC +00",
                DateTimeSetters.setDate(new Date(-63517824000000L), null, utc));
        assertParam(0, "infinity",
                DateTimeSetters.setDate(new Date(9223372036825200000L), null, utc));
        assertParam(0, "-infinity",
                DateTimeSetters.setDate(new Date(-9223372036832400000L), adelaide, utc));
        assertParam(1082, null, DateTimeSetters.setDate(null, null, utc));
        assertParam(1082, null, DateTimeSetters.setDate(null, adelaide, warsaw));
    }

    @Test
    void times() {
        ConversionContext utc = context("UTC");
        ConversionContext warsaw = context("Europe/Warsaw");
        Calendar adelaide = calendar("Australia/Adelaide");
        Time value = new Time(43200123L);
        assertParam(0, "12:00:00.123+00", DateTimeSetters.setTime(value, null, utc));
        assertParam(0, "13:00:00.123+01", DateTimeSetters.setTime(value, null, warsaw));
        // Adelaide's January 1970 offset differs from the January 2020 timestamp above.
        assertParam(0, "21:30:00.123+09:30", DateTimeSetters.setTime(value, adelaide, utc));
        PGTime withoutOwn = new PGTime(43200123L);
        assertParam(1083, "12:00:00.123+00",
                DateTimeSetters.setTime(withoutOwn, null, utc));
        assertParam(1083, "13:00:00.123+01",
                DateTimeSetters.setTime(withoutOwn, null, warsaw));
        assertParam(1083, "21:30:00.123+09:30",
                DateTimeSetters.setTime(withoutOwn, adelaide, utc));
        assertNull(withoutOwn.getCalendar());
        PGTime withOwn = new PGTime(43200123L, adelaide);
        Calendar[] arguments = {null, calendar("UTC"), calendar("Europe/Warsaw"), adelaide};
        for (Calendar argument : arguments) {
            assertParam(1266, "21:30:00.123+09:30",
                    DateTimeSetters.setTime(withOwn, argument, utc));
        }
        assertParam(0, null, DateTimeSetters.setTime(null, null, utc));
        assertParam(0, null, DateTimeSetters.setTime(null, adelaide, warsaw));
    }

    @Test
    void javaTime() {
        assertParam(1082, "2020-01-02",
                DateTimeSetters.setLocalDate(LocalDate.of(2020, 1, 2)));
        assertParam(1082, "0044-03-15 BC",
                DateTimeSetters.setLocalDate(LocalDate.of(-43, 3, 15)));
        assertParam(1082, "0001-12-31 BC",
                DateTimeSetters.setLocalDate(LocalDate.of(0, 12, 31)));
        assertParam(1082, "infinity", DateTimeSetters.setLocalDate(LocalDate.MAX));
        assertParam(1082, "-infinity", DateTimeSetters.setLocalDate(LocalDate.MIN));
        assertParam(1083, "10:11:12.123457",
                DateTimeSetters.setLocalTime(LocalTime.parse("10:11:12.1234565")));
        assertParam(1083, "24:00:00",
                DateTimeSetters.setLocalTime(LocalTime.parse("23:59:59.9999995")));
        assertParam(1083, "24:00:00", DateTimeSetters.setLocalTime(LocalTime.MAX));
        assertParam(1114, "2020-01-02 10:11:12.123457", DateTimeSetters.setLocalDateTime(
                LocalDateTime.parse("2020-01-02T10:11:12.123456789")));
        assertParam(1114, "infinity", DateTimeSetters.setLocalDateTime(LocalDateTime.MAX));
        assertParam(1114, "-infinity", DateTimeSetters.setLocalDateTime(LocalDateTime.MIN));
        assertParam(1184, "2020-01-02 10:11:12.123457+05:30",
                DateTimeSetters.setOffsetDateTime(
                        OffsetDateTime.parse("2020-01-02T10:11:12.123456789+05:30")));
        assertParam(1184, "2020-01-02 10:11:12+01:02:03",
                DateTimeSetters.setOffsetDateTime(
                        OffsetDateTime.parse("2020-01-02T10:11:12+01:02:03")));
        assertParam(1184, "infinity", DateTimeSetters.setOffsetDateTime(OffsetDateTime.MAX));
        assertParam(1266, "10:11:12.123456+05:30", DateTimeSetters.setOffsetTime(
                OffsetTime.parse("10:11:12.123456789+05:30")));
    }

    @Test
    void precisionAndRange() {
        ConversionContext utc = context("UTC");
        assertParam(0, "2020-01-02 10:11:12.123456+00",
                DateTimeSetters.setTimestamp(timestamp(123456499), null, utc));
        assertParam(0, "2020-01-02 10:11:12.123457+00",
                DateTimeSetters.setTimestamp(timestamp(123456500), null, utc));
        assertParam(1083, "23:59:59.999999",
                DateTimeSetters.setLocalTime(LocalTime.parse("23:59:59.999999499")));
        assertParam(1083, "24:00:00",
                DateTimeSetters.setLocalTime(LocalTime.parse("23:59:59.999999500")));
        assertParam(1266, "23:59:59.999999-08", DateTimeSetters.setOffsetTime(
                OffsetTime.parse("23:59:59.999999499-08:00")));
        // set.tsv's extraction hole is resolved by the historical setOffsetTime recording.
        assertParam(1266, "24:00:00-08", DateTimeSetters.setOffsetTime(
                OffsetTime.parse("23:59:59.999999500-08:00")));
        assertParam(1114, "2021-01-01 00:00:00", DateTimeSetters.setLocalDateTime(
                LocalDateTime.parse("2020-12-31T23:59:59.9999995")));
        assertParam(1184, "2021-01-01 00:00:00+00", DateTimeSetters.setOffsetDateTime(
                OffsetDateTime.parse("2020-12-31T23:59:59.9999995Z")));
        assertParam(1082, "4713-01-01 BC",
                DateTimeSetters.setLocalDate(LocalDate.of(-4712, 1, 1)));
        assertParam(1082, "-infinity",
                DateTimeSetters.setLocalDate(LocalDate.of(-4713, 12, 31)));
        assertParam(1114, "4713-01-01 00:00:00 BC", DateTimeSetters.setLocalDateTime(
                LocalDateTime.of(-4712, 1, 1, 0, 0)));
        assertParam(1114, "-infinity", DateTimeSetters.setLocalDateTime(
                LocalDateTime.of(-4712, 1, 1, 0, 0).minusNanos(1)));
        assertParam(1114, "999999999-12-31 23:59:59.5", DateTimeSetters.setLocalDateTime(
                LocalDateTime.parse("+999999999-12-31T23:59:59.499999999")));
        assertParam(1114, "infinity", DateTimeSetters.setLocalDateTime(
                LocalDateTime.parse("+999999999-12-31T23:59:59.500000000")));
        assertParam(1184, "4713-01-01 00:00:00+00 BC", DateTimeSetters.setOffsetDateTime(
                OffsetDateTime.parse("-4712-01-01T00:00Z")));
        assertParam(1184, "-infinity", DateTimeSetters.setOffsetDateTime(
                OffsetDateTime.parse("-4712-01-01T00:00+01:00")));
        assertParam(1184, "4713-01-01 01:00:00+01 BC", DateTimeSetters.setOffsetDateTime(
                OffsetDateTime.parse("-4712-01-01T01:00+01:00")));
        assertParam(1184, "999999999-12-31 23:59:59.5-18",
                DateTimeSetters.setOffsetDateTime(
                        OffsetDateTime.parse("+999999999-12-31T23:59:59.499999999-18:00")));
        assertParam(1184, "infinity", DateTimeSetters.setOffsetDateTime(
                OffsetDateTime.parse("+999999999-12-31T23:59:59.500000000-18:00")));
        assertParam(1184, "-infinity", DateTimeSetters.setOffsetDateTime(OffsetDateTime.MIN));
        assertParam(1266, "10:11:12+01:02:03",
                DateTimeSetters.setOffsetTime(OffsetTime.parse("10:11:12+01:02:03")));
        assertParam(1184, "2020-01-02 10:11:12+18", DateTimeSetters.setOffsetDateTime(
                OffsetDateTime.parse("2020-01-02T10:11:12+18:00")));
        assertParam(1184, "2020-01-02 10:11:12-18", DateTimeSetters.setOffsetDateTime(
                OffsetDateTime.parse("2020-01-02T10:11:12-18:00")));
        assertParam(1266, "00:00:00+18",
                DateTimeSetters.setOffsetTime(OffsetTime.parse("00:00+18:00")));
        assertParam(1266, "00:00:00-18",
                DateTimeSetters.setOffsetTime(OffsetTime.parse("00:00-18:00")));
        assertParam(0, "5881610-07-10 +00",
                DateTimeSetters.setDate(new Date(185543533774800000L), null, utc));
        assertParam(0, "5881610-07-10 21:00:00+00",
                DateTimeSetters.setTimestamp(new Timestamp(185543533774800000L), null, utc));
        assertParam(0, "292278994-08-17 +00",
                DateTimeSetters.setDate(new Date(Long.MAX_VALUE), null, utc));
        assertParam(0, "292278994-08-17 07:12:55.807+00",
                DateTimeSetters.setTimestamp(new Timestamp(Long.MAX_VALUE), null, utc));
        assertParam(0, "292269055-12-02 16:47:04.192+00 BC",
                DateTimeSetters.setTimestamp(new Timestamp(Long.MIN_VALUE), null, utc));
    }

    @Test
    void calendarAndOwnership() {
        ConversionContext utc = context("UTC");
        Calendar method = calendar("Australia/Adelaide");
        method.setLenient(false);
        Calendar methodBefore = snapshot(method);
        Date date = new Date(1577960000123L);
        ParamValue retainedDate = DateTimeSetters.setDate(date, method, utc);
        assertParam(0, "2020-01-02 +10:30", retainedDate);
        assertEquals(1577960000123L, date.getTime());
        assertCalendar(methodBefore, method);
        Time time = new Time(43200123L);
        ParamValue retainedTime = DateTimeSetters.setTime(time, method, utc);
        assertParam(0, "21:30:00.123+09:30", retainedTime);
        assertEquals(43200123L, time.getTime());
        assertCalendar(methodBefore, method);

        Calendar timestampMethod = calendar("UTC");
        timestampMethod.setLenient(false);
        Calendar timestampBefore = snapshot(timestampMethod);
        Timestamp ordinary = timestamp(123456789);
        long ordinaryMillis = ordinary.getTime();
        assertParam(0, "2020-01-02 10:11:12.123457+00",
                DateTimeSetters.setTimestamp(ordinary, timestampMethod, utc));
        assertEquals(ordinaryMillis, ordinary.getTime());
        assertEquals(123456789, ordinary.getNanos());
        assertCalendar(timestampBefore, timestampMethod);
        Timestamp carry = timestamp(999999500);
        long carryMillis = carry.getTime();
        assertParam(0, "2020-01-02 10:11:13+00",
                DateTimeSetters.setTimestamp(carry, timestampMethod, utc));
        assertEquals(carryMillis, carry.getTime());
        assertEquals(999999500, carry.getNanos());
        assertCalendar(timestampBefore, timestampMethod);

        Calendar own = calendar("Australia/Adelaide");
        own.setLenient(false);
        Calendar ownBefore = snapshot(own);
        PGTime pgTime = new PGTime(43200123L, own);
        assertParam(1266, "21:30:00.123+09:30",
                DateTimeSetters.setTime(pgTime, timestampMethod, utc));
        assertEquals(43200123L, pgTime.getTime());
        assertSame(own, pgTime.getCalendar());
        assertCalendar(ownBefore, own);
        assertCalendar(timestampBefore, timestampMethod);
        PGTimestamp pgTimestamp = new PGTimestamp(1577960000123L, own);
        ParamValue retainedTimestamp = DateTimeSetters.setTimestamp(
                pgTimestamp, timestampMethod, utc);
        assertParam(1184, "2020-01-02 20:43:20.123+10:30", retainedTimestamp);
        assertEquals(1577960000123L, pgTimestamp.getTime());
        assertEquals(123000000, pgTimestamp.getNanos());
        assertSame(own, pgTimestamp.getCalendar());
        assertCalendar(ownBefore, own);
        assertCalendar(timestampBefore, timestampMethod);
        PGTime noTimeCalendar = new PGTime(43200123L);
        assertParam(1083, "21:30:00.123+09:30",
                DateTimeSetters.setTime(noTimeCalendar, method, utc));
        assertNull(noTimeCalendar.getCalendar());
        assertEquals(43200123L, noTimeCalendar.getTime());
        assertCalendar(methodBefore, method);
        PGTimestamp noTimestampCalendar = new PGTimestamp(1577960000123L);
        assertParam(1114, "2020-01-02 20:43:20.123+10:30",
                DateTimeSetters.setTimestamp(noTimestampCalendar, method, utc));
        assertNull(noTimestampCalendar.getCalendar());
        assertEquals(1577960000123L, noTimestampCalendar.getTime());
        assertEquals(123000000, noTimestampCalendar.getNanos());
        assertCalendar(methodBefore, method);

        GregorianCalendar proleptic = calendar("UTC");
        proleptic.setGregorianChange(new java.util.Date(Long.MIN_VALUE));
        proleptic.setLenient(false);
        proleptic.setTimeInMillis(-63517824000000L);
        Calendar prolepticBefore = snapshot(proleptic);
        Date ancientDate = new Date(-63517824000000L);
        Timestamp ancientTimestamp = new Timestamp(-63517824000000L);
        assertParam(0, "0044-03-17 BC +00",
                DateTimeSetters.setDate(ancientDate, proleptic, utc));
        assertCalendar(prolepticBefore, proleptic);
        assertEquals(-63517824000000L, ancientDate.getTime());
        assertParam(0, "0044-03-17 00:00:00+00 BC",
                DateTimeSetters.setTimestamp(ancientTimestamp, proleptic, utc));
        assertCalendar(prolepticBefore, proleptic);
        assertEquals(-63517824000000L, ancientTimestamp.getTime());
        assertEquals(0, ancientTimestamp.getNanos());
        Calendar buddhist = Calendar.getInstance(TimeZone.getTimeZone("UTC"),
                Locale.forLanguageTag("th-TH-u-ca-buddhist"));
        buddhist.setTimeInMillis(946684800000L);
        buddhist.setLenient(false);
        Calendar buddhistBefore = snapshot(buddhist);
        Timestamp modern = new Timestamp(1577960000123L);
        assertParam(0, "2020-01-02 10:13:20.123+00",
                DateTimeSetters.setTimestamp(modern, buddhist, utc));
        assertCalendar(buddhistBefore, buddhist);
        assertEquals(1577960000123L, modern.getTime());
        assertEquals(123000000, modern.getNanos());

        date.setTime(0);
        time.setTime(0);
        method.setTimeZone(TimeZone.getTimeZone("Europe/Warsaw"));
        method.setTimeInMillis(0);
        pgTimestamp.setTime(0);
        pgTimestamp.setNanos(987654321);
        timestampMethod.setTimeZone(TimeZone.getTimeZone("Europe/Warsaw"));
        timestampMethod.setTimeInMillis(0);
        own.setTimeZone(TimeZone.getTimeZone("UTC"));
        own.setTimeInMillis(0);
        assertParam(0, "1970-01-01 +00",
                DateTimeSetters.setDate(new Date(0), null, utc));
        assertParam(0, "00:00:00+00",
                DateTimeSetters.setTime(new Time(0), null, utc));
        assertParam(0, "1970-01-01 00:00:00+00",
                DateTimeSetters.setTimestamp(new Timestamp(0), null, utc));
        assertParam(0, "2020-01-02 +10:30", retainedDate);
        assertParam(0, "21:30:00.123+09:30", retainedTime);
        assertParam(1184, "2020-01-02 20:43:20.123+10:30", retainedTimestamp);

        byte[] expected = "2020-01-02 20:43:20.123+10:30".getBytes(StandardCharsets.UTF_8);
        byte[] first = retainedTimestamp.bytes();
        byte[] second = retainedTimestamp.bytes();
        assertEquals(0, retainedTimestamp.format());
        assertArrayEquals(expected, first);
        assertArrayEquals(expected, second);
        assertNotSame(first, second);
        first[0] = 0;
        assertParam(1184, "2020-01-02 20:43:20.123+10:30", retainedTimestamp);
        assertArrayEquals(expected, second);
        assertArrayEquals(expected, retainedTimestamp.bytes());
        assertEquals(0, retainedTimestamp.format());
        ParamValue nullDate = DateTimeSetters.setDate(null, method, utc);
        assertParam(1082, null, nullDate);
        assertNull(nullDate.bytes());
        assertEquals(0, nullDate.format());
        ParamValue nullTime = DateTimeSetters.setTime(null, method, utc);
        assertParam(0, null, nullTime);
        assertNull(nullTime.bytes());
        assertEquals(0, nullTime.format());
        ParamValue nullTimestamp = DateTimeSetters.setTimestamp(null, method, utc);
        assertParam(0, null, nullTimestamp);
        assertNull(nullTimestamp.bytes());
        assertEquals(0, nullTimestamp.format());
    }

    @Test
    void featureSmoke() {
        Calendar own = calendar("Australia/Adelaide");
        Calendar argument = calendar("UTC");
        Calendar ownBefore = snapshot(own);
        Calendar argumentBefore = snapshot(argument);
        PGTimestamp value = new PGTimestamp(1577960000123L, own);
        assertParam(1184, "2020-01-02 20:43:20.123+10:30",
                DateTimeSetters.setTimestamp(value, argument, context("UTC")));
        assertEquals(1577960000123L, value.getTime());
        assertEquals(123000000, value.getNanos());
        assertSame(own, value.getCalendar());
        assertCalendar(ownBefore, own);
        assertCalendar(argumentBefore, argument);
        assertParam(1184, "2020-01-02 10:11:12.123457+05:30",
                DateTimeSetters.setOffsetDateTime(
                        OffsetDateTime.parse("2020-01-02T10:11:12.123456789+05:30")));
        assertParam(1266, "10:11:12.123456+05:30", DateTimeSetters.setOffsetTime(
                OffsetTime.parse("10:11:12.123456789+05:30")));
    }

    private static ConversionContext context(String zone) {
        return new ConversionContext(TimeZone.getTimeZone(zone), null, false, false);
    }

    private static GregorianCalendar calendar(String zone) {
        GregorianCalendar result = new GregorianCalendar(TimeZone.getTimeZone(zone));
        result.setTimeInMillis(946684800000L);
        return result;
    }

    private static Timestamp timestamp(int nanos) {
        Timestamp result = new Timestamp(1577959872000L);
        result.setNanos(nanos);
        return result;
    }

    private static Calendar snapshot(Calendar calendar) {
        for (int field = 0; field < Calendar.FIELD_COUNT; field++) {
            calendar.get(field);
        }
        return (Calendar) calendar.clone();
    }

    private static void assertCalendar(Calendar expected, Calendar actual) {
        assertEquals(expected, actual);
        assertEquals(expected.getClass(), actual.getClass());
        assertEquals(expected.getTimeZone(), actual.getTimeZone());
        assertEquals(expected.getTimeInMillis(), actual.getTimeInMillis());
        assertEquals(expected.isLenient(), actual.isLenient());
        for (int field = 0; field < Calendar.FIELD_COUNT; field++) {
            assertEquals(expected.get(field), actual.get(field), "Calendar field " + field);
        }
        if (expected instanceof GregorianCalendar) {
            assertEquals(((GregorianCalendar) expected).getGregorianChange(),
                    ((GregorianCalendar) actual).getGregorianChange());
        }
    }

    private static void assertParam(int oid, String text, ParamValue value) {
        assertEquals(oid, value.oid());
        assertEquals(text, value.text());
    }
}
