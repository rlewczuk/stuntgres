package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class DriverUrlTest {
    @Test
    void recordedForms() {
        // Probe A1: org.postgresql.Driver.parseURL, pgjdbc 42.7.13 / PostgreSQL 18.6.
        assertUrl("", props("PGDBNAME", "", "PGHOST", "localhost", "PGPORT", "5432"));
        assertUrl("db", props("PGDBNAME", "db", "PGHOST", "localhost", "PGPORT", "5432"));
        assertUrl("/", null);
        assertUrl("/db", null);
        assertUrl("//", props("PGHOST", "localhost", "PGPORT", "5432"));
        assertUrl("///", props("PGHOST", "localhost", "PGPORT", "5432"));
        assertUrl("///db", props("PGDBNAME", "db", "PGHOST", "", "PGPORT", "5432"));
        assertUrl("//h", null);
        assertUrl("//h/", props("PGHOST", "h", "PGPORT", "5432"));
        assertUrl("//h/db", props("PGDBNAME", "db", "PGHOST", "h", "PGPORT", "5432"));
        assertUrl("//h:7/db", props("PGDBNAME", "db", "PGHOST", "h", "PGPORT", "7"));
        assertUrl("//h:7/db?user=u&x&y=a%20b&user=v",
                props("PGDBNAME", "db", "PGHOST", "h", "PGPORT", "7",
                        "user", "v", "x", "", "y", "a b"));
        assertUrl("//h1:1,h2/db",
                props("PGDBNAME", "db", "PGHOST", "h1,h2", "PGPORT", "1,5432"));
        assertUrl("//[::1]:5/db",
                props("PGDBNAME", "db", "PGHOST", "[::1]", "PGPORT", "5"));
        assertUrl("//h/db/x", null);
        assertUrl("//h:0/db", null);
        assertUrl("//h:x/db", null);
        assertUrl("//h/d%20b?a=%zz", null);
        assertUrl("//:9/db", props("PGDBNAME", "db", "PGHOST", "localhost", "PGPORT", "9"));
        // Preserve both foreign-prefix rows, rather than replacing every original prefix.
        assertNull(DriverUrl.parse("jdbc:postgresql://h/db", null));
        assertNull(DriverUrl.parse("JDBC:STUNTGRES://h/db", null));
    }

    @Test
    void foreignPrefixes() {
        assertEquals("jdbc:stuntgres:", DriverUrl.PREFIX);
        for (String url : new String[] {"jdbc:postgresql://h/db", "JDBC:STUNTGRES://h/db", ""}) {
            assertFalse(DriverUrl.hasPrefix(url), url);
            assertNull(DriverUrl.parse(url, null), url);
        }
        assertTrue(DriverUrl.hasPrefix("jdbc:stuntgres:"));
        assertTrue(DriverUrl.hasPrefix("jdbc:stuntgres:/"));
        assertNull(DriverUrl.parse("jdbc:stuntgres:/", null));
        assertThrows(NullPointerException.class, () -> DriverUrl.parse(null, null));
    }

    @Test
    void defaultsAreVisible() {
        // CORE 3.1 specifies live defaults; pgjdbc 42.7.13 instead copies them.
        Properties ancestor = props("ancestor", "before");
        Properties defaults = new Properties(ancestor);
        defaults.putAll(props("user", "du", "password", "dp", "custom", "before",
                "PGDBNAME", "ddb", "PGHOST", "caller", "PGPORT", "9999"));
        Properties original = (Properties) defaults.clone();
        Properties result = DriverUrl.parse("jdbc:stuntgres://h/", defaults);
        assertNotSame(defaults, result);
        assertEquals(props("PGHOST", "h", "PGPORT", "5432"), result);
        assertEquals("ddb", result.getProperty("PGDBNAME"));
        assertEquals("du", result.getProperty("user"));
        assertEquals("dp", result.getProperty("password"));
        assertEquals("before", result.getProperty("custom"));
        assertEquals("before", result.getProperty("ancestor"));
        assertEquals(original, defaults);
        for (String key : new String[] {"PGDBNAME", "user", "password", "custom", "ancestor"}) {
            assertFalse(result.containsKey(key), key);
        }
        defaults.setProperty("custom", "after");
        defaults.setProperty("user", "changed");
        ancestor.setProperty("ancestor", "after");
        assertEquals("after", result.getProperty("custom"));
        assertEquals("changed", result.getProperty("user"));
        assertEquals("after", result.getProperty("ancestor"));
        Properties local = DriverUrl.parse(
                "jdbc:stuntgres://h/db?user=url&custom=local", defaults);
        defaults.setProperty("PGDBNAME", "later");
        defaults.setProperty("user", "later");
        defaults.setProperty("custom", "later");
        assertEquals(props("PGHOST", "h", "PGPORT", "5432", "PGDBNAME", "db",
                "user", "url", "custom", "local"), local);
        assertEquals("url", local.getProperty("user"));
        assertEquals("local", local.getProperty("custom"));
        local.setProperty("password", "owned");
        result.setProperty("custom", "owned");
        assertEquals("dp", defaults.getProperty("password"));
        assertEquals("later", defaults.getProperty("custom"));
        for (String url : new String[] {"jdbc:stuntgres:", "jdbc:stuntgres:?x=1",
                "jdbc:stuntgres:db", "jdbc:stuntgres://", "jdbc:stuntgres:///"}) {
            Properties parsed = DriverUrl.parse(url, defaults);
            assertEquals("localhost", parsed.get("PGHOST"), url);
            assertEquals("5432", parsed.get("PGPORT"), url);
        }
        Properties separate = DriverUrl.parse("jdbc:stuntgres://h/", defaults);
        assertNotSame(result, separate);
        assertEquals("later", separate.getProperty("custom"));
        assertNull(DriverUrl.parse("jdbc:stuntgres://h:x/db", defaults));
        assertEquals("caller", defaults.getProperty("PGHOST"));
        assertEquals("9999", defaults.getProperty("PGPORT"));
    }

    @Test
    void harnessForm() {
        Properties defaults = props("user", "u", "password", "p");
        Properties result = DriverUrl.parse("jdbc:stuntgres://127.0.0.1:5433/t00001", defaults);
        assertEquals(props("PGHOST", "127.0.0.1", "PGPORT", "5433", "PGDBNAME", "t00001"),
                result);
        assertEquals("u", result.getProperty("user"));
        assertEquals("p", result.getProperty("password"));
        assertFalse(result.containsKey("user"));
        assertFalse(result.containsKey("password"));
        assertEquals(props("user", "u", "password", "p"), defaults);
    }

    @Test
    void decodingAndQueryTokens() {
        // Extra literals from org.postgresql.Driver.parseURL, pgjdbc 42.7.13 UrlProbe.
        assertUrl("//h/db?&x=1&&", hostDb("db", "x", "1"));
        assertUrl("//h/db?x=a=b", hostDb("db", "x", "a=b"));
        assertUrl("//h/db?=x", hostDb("db", "", "x"));
        assertUrl("//h/db?x=1?y=2", hostDb("db", "x", "1?y=2"));
        assertUrl("//h/d+b", hostDb("d b"));
        assertUrl("//h/d%2Fb", hostDb("d/b"));
        assertUrl("//h/d%00b", hostDb("d\0b"));
        assertUrl("//h/db#fragment", hostDb("db#fragment"));
        assertUrl("//h/db?x=%C3%28", hostDb("db", "x", "\uFFFD("));
        assertUrl("//h%20x/db",
                props("PGHOST", "h%20x", "PGPORT", "5432", "PGDBNAME", "db"));
        assertUrl("//h/db?PGHOST=other&PGDBNAME=over",
                props("PGHOST", "other", "PGPORT", "5432", "PGDBNAME", "over"));
        assertUrl("//h/db?x=%zz", null);
    }

    @Test
    void specifiedProjectSyntax() {
        // CORE 3.1 project rules, not observed pgjdbc parity: names decode and % is checked
        // everywhere. Literal keys are not pgjdbc aliases; short database has no raw slash.
        assertUrl("?u%73er=a+b", props("PGHOST", "localhost", "PGPORT", "5432", "user", "a b"));
        assertUrl("//h/db?user=first&u%73er=last", hostDb("db", "user", "last"));
        assertUrl("//h/db?host=other&port=7&dbname=over",
                hostDb("db", "host", "other", "port", "7", "dbname", "over"));
        assertUrl("?%zz=x", null);
        assertUrl("//h%zz/db", null);
        assertUrl("d%", null);
        assertUrl("d%2", null);
        assertUrl("d/b", null);
        assertUrl("d+b", props("PGHOST", "localhost", "PGPORT", "5432", "PGDBNAME", "d b"));
        assertUrl("?", props("PGHOST", "localhost", "PGPORT", "5432"));
    }

    @Test
    void hostsAndFinalPorts() {
        // UrlProbe observations retain signed/zero-padded spellings and permissive hosts.
        assertUrl("//h:+1/db", props("PGHOST", "h", "PGPORT", "+1", "PGDBNAME", "db"));
        assertUrl("//h:01/db", props("PGHOST", "h", "PGPORT", "01", "PGDBNAME", "db"));
        assertUrl("//[::1]/db",
                props("PGHOST", "[::1]", "PGPORT", "5432", "PGDBNAME", "db"));
        assertUrl("//h,,:4/db",
                props("PGHOST", "h,,localhost", "PGPORT", "5432,5432,4", "PGDBNAME", "db"));
        assertUrl("//::1/db", props("PGHOST", ":", "PGPORT", "1", "PGDBNAME", "db"));
        assertUrl("//[::1/db", props("PGHOST", "[:", "PGPORT", "1", "PGDBNAME", "db"));
        for (String suffix : new String[] {"//h:65536/db", "//h:/db", "//h: 1/db",
                "//h/db?PGPORT=x", "//[::1]:/db", "//h:-1/db", "//h:2147483648/db",
                "//h1,h2/db?PGPORT=7"}) {
            assertUrl(suffix, null);
        }
        // Contract: validate the final query override and parallel host/port list lengths.
        assertUrl("//h:x/db?PGPORT=9",
                props("PGHOST", "h", "PGPORT", "9", "PGDBNAME", "db"));
        assertUrl("//h:65535/db",
                props("PGHOST", "h", "PGPORT", "65535", "PGDBNAME", "db"));
        assertUrl("//h1,h2/db?PGPORT=8,9",
                props("PGHOST", "h1,h2", "PGPORT", "8,9", "PGDBNAME", "db"));
    }

    @Test
    void trailingListFields() {
        // org.postgresql.Driver.parseURL, pgjdbc 42.7.13: url-probe-trailing.log.
        assertUrl("//h/db?PGHOST=h,&PGPORT=7",
                props("PGDBNAME", "db", "PGHOST", "h,", "PGPORT", "7"));
        assertUrl("//h/db?PGHOST=h,,&PGPORT=7",
                props("PGDBNAME", "db", "PGHOST", "h,,", "PGPORT", "7"));
        assertUrl("//h/db?PGHOST=,&PGPORT=7", null);
        assertUrl("//h/db?PGPORT=7,",
                props("PGDBNAME", "db", "PGHOST", "h", "PGPORT", "7,"));
        assertUrl("//h/db?PGPORT=,", null);
        assertUrl("//h/db?PGHOST=&PGPORT=7",
                props("PGDBNAME", "db", "PGHOST", "", "PGPORT", "7"));
    }

    @Test
    void trailingAuthorityFields() {
        // org.postgresql.Driver.parseURL, pgjdbc 42.7.13: url-probe-authority.log.
        assertUrl("//h,/db", props("PGDBNAME", "db", "PGHOST", "h", "PGPORT", "5432"));
        assertUrl("//h,,/db", props("PGDBNAME", "db", "PGHOST", "h", "PGPORT", "5432"));
        assertUrl("//,h,/db",
                props("PGDBNAME", "db", "PGHOST", ",h", "PGPORT", "5432,5432"));
        assertUrl("//h:7,,/db", props("PGDBNAME", "db", "PGHOST", "h", "PGPORT", "7"));
    }

    private static void assertUrl(String suffix, Properties expected) {
        assertEquals(expected, DriverUrl.parse("jdbc:stuntgres:" + suffix, null), suffix);
    }

    private static Properties hostDb(String database, String... extra) {
        Properties expected = props("PGHOST", "h", "PGPORT", "5432", "PGDBNAME", database);
        expected.putAll(props(extra));
        return expected;
    }

    private static Properties props(String... entries) {
        Properties result = new Properties();
        for (int i = 0; i < entries.length; i += 2) {
            result.setProperty(entries[i], entries[i + 1]);
        }
        return result;
    }
}
