package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

// Literals follow JDBC-TYPES sections 6.9 and 13; formatter text was recorded from
// pgjdbc PreparedStatement.setObject(Map hstore) in set.tsv.
@UnitTest
class HstoreTextTest {
    @Test
    void parsesNullAndPreservesTextOrder() {
        Map<String, String> actual = HstoreText.parse("\"a\"=>\"1\", \"b\"=>NULL");
        assertInstanceOf(LinkedHashMap.class, actual);
        assertEquals(2, actual.size());
        assertEquals("1", actual.get("a"));
        assertTrue(actual.containsKey("b"));
        assertNull(actual.get("b"));
        assertEquals(List.of("a", "b"), new ArrayList<>(actual.keySet()));
    }

    @Test
    void parsesEmptyText() {
        Map<String, String> actual = HstoreText.parse("");
        assertInstanceOf(LinkedHashMap.class, actual);
        assertTrue(actual.isEmpty());
    }

    @Test
    void parsesEscapedQuoteAndEmptyValue() {
        Map<String, String> actual = HstoreText.parse("\"k 1\"=>\"v\\\"x\", \"k2\"=>\"\"");
        Map<String, String> expected = new LinkedHashMap<>();
        expected.put("k 1", "v\"x");
        expected.put("k2", "");
        assertEquals(expected, actual);
        assertEquals(List.of("k 1", "k2"), new ArrayList<>(actual.keySet()));
    }

    @Test
    void formatsEscapesInIterationOrder() {
        Map<String, String> map = new LinkedHashMap<>();
        map.put("a", "1");
        map.put("b", null);
        map.put("k \"q\"", "v\\x");
        assertEquals("\"a\"=>\"1\", \"b\"=>NULL, \"k \\\"q\\\"\"=>\"v\\\\x\"",
                HstoreText.format(map));
        assertEquals(3, map.size());
        assertEquals("1", map.get("a"));
        assertTrue(map.containsKey("b"));
        assertNull(map.get("b"));
        assertEquals("v\\x", map.get("k \"q\""));
        assertEquals(List.of("a", "b", "k \"q\""), new ArrayList<>(map.keySet()));
    }

    @Test
    void formatsEmptyMap() {
        assertEquals("", HstoreText.format(new LinkedHashMap<>()));
    }

    @Test
    void roundTripsCanonicalText() {
        String text = "\"a\"=>\"1\", \"b\"=>NULL";
        assertEquals(text, HstoreText.format(HstoreText.parse(text)));
    }

    @Test
    void distinguishesNullFromQuotedNull() {
        Map<String, String> actual = HstoreText.parse("\"n\"=>NULL, \"s\"=>\"NULL\"");
        Map<String, String> expected = new LinkedHashMap<>();
        expected.put("n", null);
        expected.put("s", "NULL");
        assertEquals(expected, actual);
        assertTrue(actual.containsKey("n"));
        assertNull(actual.get("n"));
        assertEquals(List.of("n", "s"), new ArrayList<>(actual.keySet()));
        assertEquals("\"n\"=>NULL, \"s\"=>\"NULL\"", HstoreText.format(expected));
    }

    @Test
    void decodesEscapedBackslashesInTextOrder() {
        Map<String, String> actual = HstoreText.parse("\"z\\\\key\"=>\"v\\\\x\", \"a\"=>\"2\"");
        Map<String, String> expected = new LinkedHashMap<>();
        expected.put("z\\key", "v\\x");
        expected.put("a", "2");
        assertEquals(expected, actual);
        assertEquals(List.of("z\\key", "a"), new ArrayList<>(actual.keySet()));
    }

    @Test
    void ownsIndependentParsedMaps() {
        String text = "\"a\"=>\"1\", \"b\"=>NULL";
        Map<String, String> first = HstoreText.parse(text);
        Map<String, String> second = HstoreText.parse(text);
        assertInstanceOf(LinkedHashMap.class, first);
        assertInstanceOf(LinkedHashMap.class, second);
        assertNotSame(first, second);
        first.put("c", "3");
        Map<String, String> expected = new LinkedHashMap<>();
        expected.put("a", "1");
        expected.put("b", null);
        assertEquals(expected, second);
        assertEquals(List.of("a", "b"), new ArrayList<>(second.keySet()));
        assertEquals(3, first.size());
        assertEquals("3", first.get("c"));
        assertEquals(List.of("a", "b", "c"), new ArrayList<>(first.keySet()));
    }

    @Test
    void formatsObjectText() {
        Map<Object, Object> map = new LinkedHashMap<>();
        map.put(7, 8L);
        assertEquals("\"7\"=>\"8\"", HstoreText.format(map));
    }
}
