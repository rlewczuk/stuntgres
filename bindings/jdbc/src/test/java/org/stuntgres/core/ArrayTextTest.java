package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.SQLException;
import java.util.HashMap;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

// Raw literals follow JDBC-TYPES sections 9.1 and 13. Recorded text is from
// pgjdbc 42.7.13 / PostgreSQL 18.6 values.tsv; leaves intentionally remain Strings.
@UnitTest
class ArrayTextTest {
    @Test
    void literals() throws SQLException {
        assertParsed("{1,NULL,\"a b\",\"NULL\",\"\"}", ',',
                new Object[]{"1", null, "a b", "NULL", ""}, 1);
        assertParsed("{}", ',', new Object[]{}, 1);
        assertParsed("{ 1 , 2 }", ',', new Object[]{"1", "2"}, 1);
        assertParsed("{\"e\\\"f\",\"g\\\\h\"}", ',', new Object[]{"e\"f", "g\\h"}, 1);
        assertParsed("{a\\,b}", ',', new Object[]{"a,b"}, 1);
        assertParsed("{null}", ',', new Object[]{"null"}, 1);
    }

    @Test
    void boundsAndNesting() throws SQLException {
        assertParsed("[0:2]={1,2,3}", ',', new Object[]{"1", "2", "3"}, 1);
        assertParsed("[2:3][0:1]={{1,2},{3,4}}", ',',
                new Object[]{new Object[]{"1", "2"}, new Object[]{"3", "4"}}, 2);
        assertParsed("{{{1}}}", ',', new Object[]{new Object[]{new Object[]{"1"}}}, 3);
        assertParsed("{}", ',', new Object[]{}, 1);
    }

    @Test
    void delimiter() throws SQLException {
        assertParsed("{(1,2),(3,4);(5,6),(7,8)}", ';',
                new Object[]{"(1,2),(3,4)", "(5,6),(7,8)"}, 1);
    }

    @Test
    void malformed() {
        String[][] cases = {
            {"1,2", "Cannot read \"1,2\" as an array."},
            {"", "Cannot read \"\" as an array."},
            {"{1,2", "Cannot read \"{1,2\" as an array."},
            {"{1}x", "Cannot read \"{1}x\" as an array."},
            {"{\"a}", "Cannot read \"{\"a}\" as an array."}
        };
        for (String[] test : cases) {
            PSQLException error = assertThrows(PSQLException.class,
                    () -> ArrayText.parse(test[0], ','), test[0]);
            assertEquals(PSQLException.class, error.getClass(), test[0]);
            assertEquals("22000", error.getSQLState(), test[0]);
            assertEquals(test[1], error.getMessage(), test[0]);
        }
    }

    @Test
    void whitespaceAndQuotedSyntax() throws SQLException {
        assertParsed("{a b,a\tb,a\nb,a\rb,a\fb,a\u000bb}", ',',
                new Object[]{"ab", "ab", "ab", "ab", "ab", "ab"}, 1);
        assertParsed("{\"a b\",\"a\tb\",\"a\nb\",\"a\rb\",\"a\fb\",\"a\u000bb\",\" a \"}", ',',
                new Object[]{"a b", "a\tb", "a\nb", "a\rb", "a\fb", "a\u000bb", " a "}, 1);
        assertParsed("{a\\ b}", ',', new Object[]{"a b"}, 1);
        assertParsed("{\"{x}\",\"}\",\"a;b\",\"a'b\",\"ü😀\",\"NULL\",\"null\",\"\"}", ',',
                new Object[]{"{x}", "}", "a;b", "a'b", "ü😀", "NULL", "null", ""}, 1);
    }

    @Test
    void ownedResultsAndFirstBranchDimensions() throws SQLException {
        Object[] first = ArrayText.parse("{{1,2},{3,4}}", ',');
        Object[] second = ArrayText.parse("{{1,2},{3,4}}", ',');
        assertArrayEquals(new Object[]{new Object[]{"1", "2"}, new Object[]{"3", "4"}}, first);
        assertArrayEquals(new Object[]{new Object[]{"1", "2"}, new Object[]{"3", "4"}}, second);
        assertNotSame(first, second);
        assertNotSame(first[0], second[0]);
        assertNotSame(first[1], second[1]);
        assertNotSame(first[0], first[1]);
        ((Object[]) first[0])[0] = "changed";
        assertArrayEquals(new Object[]{new Object[]{"1", "2"}, new Object[]{"3", "4"}}, second);
        first[0] = "replaced";
        assertArrayEquals(new Object[]{"replaced", new Object[]{"3", "4"}}, first);
        assertArrayEquals(new Object[]{new Object[]{"1", "2"}, new Object[]{"3", "4"}}, second);

        Object[][] branches = {
            {"a", new Object[]{new Object[]{"b"}}},
            {null, new Object[]{new Object[]{"b"}}},
            {new Object[]{}, new Object[]{new Object[]{"b"}}},
            {new Object[]{new Object[]{"a"}}, "b"}
        };
        Object[][] unchanged = {
            {"a", new Object[]{new Object[]{"b"}}},
            {null, new Object[]{new Object[]{"b"}}},
            {new Object[]{}, new Object[]{new Object[]{"b"}}},
            {new Object[]{new Object[]{"a"}}, "b"}
        };
        int[] dimensions = {1, 1, 2, 3};
        for (int index = 0; index < branches.length; index++) {
            assertEquals(dimensions[index], ArrayText.dimensions(branches[index]));
            assertArrayEquals(unchanged[index], branches[index]);
        }
    }

    @Test
    void splitElements() {
        assertSplit("pg_class", ',');
        assertSplit("1", ',');
        assertSplit("-,2", ',', "2");
        assertSplit("a,b", ',', "b");
        assertSplit("{1,2,3}", ',', "1", "2", "3");
        assertSplit("{}", ',');
        assertSplit("{(1,2),(3,4);(5,6),(7,8)}", ';', "(1,2),(3,4)", "(5,6),(7,8)");
        assertSplit("{a,NULL,\"NULL\",\"\",\"a b\"}", ',', "a", null, "NULL", "", "a b");
        assertSplit("{a b,a\tb}", ',', "ab", "ab");
        assertSplit("{\"a b\",\"a\tb\"}", ',', "a b", "a\tb");
        assertSplit("{\"a,b\",c}", ',', "a,b", "c");
        assertSplit("{a\\,b}", ',', "a,b");
        assertSplit("{{1,2},{3,4}}", ',',
                new Object[] {"1", "2"}, new Object[] {"3", "4"});

        ArrayIndexOutOfBoundsException empty = assertThrows(ArrayIndexOutOfBoundsException.class,
                () -> ArrayText.splitElements("", ','));
        assertEquals("Index 0 out of bounds for length 0", empty.getMessage());
        ArrayIndexOutOfBoundsException unbounded = assertThrows(
                ArrayIndexOutOfBoundsException.class,
                () -> ArrayText.splitElements("[(1,2),(3,4)]", ','));
        assertEquals("Index 13 out of bounds for length 13", unbounded.getMessage());
    }

    @Test
    void trimMoneyEquivalence() {
        Map<String, String[]> texts = new HashMap<>();
        for (String[] row : TestData.rows("values.tsv")) {
            texts.put(row[0], new String[] {row[6], row[7], row[8]});
        }
        int rows = 0;
        for (String[] row : TestData.rows("get-other.tsv")) {
            String cell = row[3];
            int marker = cell.indexOf(":toString=");
            if (marker < 0) {
                continue;
            }
            String[] zones = texts.get(row[0]);
            assertNotNull(zones, row[0]);
            String text = TestData.unescape(zones[0]);
            if (text == null || !text.equals(TestData.unescape(zones[1]))
                    || !text.equals(TestData.unescape(zones[2]))) {
                continue;
            }
            String recorded = cell.substring(marker + ":toString=".length());
            assertEquals(TestData.escape(NumberText.withoutCurrency(text)), recorded, row[0]);
            rows++;
        }
        assertEquals(538, rows);
    }

    @Test
    void recordedValues() throws SQLException {
        Map<String, Object[]> expected = new HashMap<>();
        expected.put("array-001", new Object[]{});
        expected.put("array-002", new Object[]{"1", "2", "3"});
        expected.put("array-003", new Object[]{"1", null, "3"});
        expected.put("array-004", new Object[]{new Object[]{"1", "2"}, new Object[]{"3", "4"}});
        expected.put("array-005", new Object[]{"1", "2", "3"});
        expected.put("array-006", new Object[]{new Object[]{new Object[]{"1"}}});
        expected.put("array-007", new Object[]{new Object[]{"1", "2"}, new Object[]{"3", "4"}});
        expected.put("array-008", new Object[]{null});
        expected.put("array-009", new Object[]{new Object[]{"1", null}, new Object[]{null, "4"}});
        expected.put("array-010", new Object[]{"5", "6"});
        expected.put("array-011", new Object[]{});
        expected.put("array-012", new Object[]{"a", "b"});
        expected.put("array-013", new Object[]{"a b", "c,d", "e\"f", "g\\h", null, "NULL", ""});
        expected.put("array-014", new Object[]{new Object[]{"a", "b"}, new Object[]{"c", "d"}});
        expected.put("array-015", new Object[]{"😀"});
        expected.put("array-016", new Object[]{"{x}", "a'b"});
        expected.put("array-017", new Object[]{"1", "2"});
        expected.put("array-018", new Object[]{"t", "f"});
        expected.put("array-019", new Object[]{" a "});
        expected.put("array-020", new Object[]{"a\nb"});
        expected.put("array-021", new Object[]{"a", "b"});
        expected.put("array-022", new Object[]{"ab", null});
        expected.put("array-023", new Object[]{"ab ", "cd "});
        expected.put("array-024", new Object[]{"ab"});
        expected.put("array-025", new Object[]{"pg_class", "x"});
        expected.put("array-026", new Object[]{"a", "b"});
        expected.put("array-027", new Object[]{"t", "f", null});
        expected.put("array-028", new Object[]{});
        expected.put("array-029", new Object[]{new Object[]{"t"}, new Object[]{"f"}});
        expected.put("array-030", new Object[]{"1", "-1", "32767"});
        expected.put("array-031", new Object[]{null});
        expected.put("array-032", new Object[]{"9223372036854775807", "-1", null});
        expected.put("array-033", new Object[]{"1", "4294967295"});
        expected.put("array-034", new Object[]{"1.5", "NaN", "Infinity", "-Infinity", null});
        expected.put("array-035", new Object[]{"1.5", "NaN", "-0", "1e+300"});
        expected.put("array-036", new Object[]{new Object[]{"1", "2"}, new Object[]{"3", "4"}});
        expected.put("array-037", new Object[]{"1.50", "NaN", null});
        expected.put("array-038", new Object[]{"Infinity", "-Infinity"});
        expected.put("array-039", new Object[]{"1", "2"});
        expected.put("array-040", new Object[]{"1.50"});
        expected.put("array-041", new Object[]{"$1.00", "-$2.50"});
        expected.put("array-042", new Object[]{"$1,234.00"});
        expected.put("array-043", new Object[]{"\\x00ff", "\\x", null});
        expected.put("array-044", new Object[]{"2020-01-02", "infinity", null});
        expected.put("array-045", new Object[]{"0044-03-15 BC"});
        expected.put("array-046", new Object[]{"10:11:12", "23:59:59.999999"});
        expected.put("array-047", new Object[]{"10:11:12+02", "00:00:00-08"});
        expected.put("array-048", new Object[]{"2020-01-02 10:11:12", "infinity", null});
        expected.put("array-049", new Object[]{"2020-01-02 10:11:12+00", "2020-06-15 12:00:00+00"});
        expected.put("array-050", new Object[]{"1 day", "01:00:00"});
        expected.put("array-051", new Object[]{"a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", null});
        expected.put("array-052", new Object[]{"{\"a\":1}", "[1,2]", null});
        expected.put("array-053", new Object[]{"{\"a\": 1}"});
        expected.put("array-054", new Object[]{"<a/>"});
        expected.put("array-055", new Object[]{"1", "0"});
        expected.put("array-056", new Object[]{"10101010"});
        expected.put("array-057", new Object[]{"101", "1"});
        expected.put("array-058", new Object[]{"192.168.1.1", "::1"});
        expected.put("array-059", new Object[]{"10.0.0.0/8"});
        expected.put("array-060", new Object[]{"08:00:2b:01:02:03"});
        expected.put("array-061", new Object[]{"(1,2)", "(3,4)"});
        expected.put("array-062", new Object[]{});
        expected.put("array-063", new Object[]{"(3,4),(1,2)", "(7,8),(5,6)"});
        expected.put("array-064", new Object[]{"<(1,2),3>"});
        expected.put("array-065", new Object[]{"{1,2,3}"});
        expected.put("array-066", new Object[]{"[(1,2),(3,4)]"});
        expected.put("array-067", new Object[]{"((1,2),(3,4))"});
        expected.put("array-068", new Object[]{"((1,2),(3,4))"});
        expected.put("array-069", new Object[]{"ok", "sad", null});
        expected.put("array-070", new Object[]{"red"});
        expected.put("array-071", new Object[]{"(1,a)"});
        expected.put("array-072", new Object[]{"[1,5)"});
        expected.put("array-073", new Object[]{"\"a\"=>\"1\""});
        expected.put("array-074", new Object[]{"'a'"});
        expected.put("array-075", new Object[]{"c1"});
        expected.put("array-076", new Object[]{"1", "2"});
        expected.put("array-077", new Object[]{"pg_class"});
        assertEquals(77, expected.size());
        Object[][] zoned = {
            {"2020-01-02 10:11:12+00", "2020-06-15 12:00:00+00"},
            {"2020-01-02 05:11:12-05", "2020-06-15 08:00:00-04"},
            {"2020-01-02 15:41:12+05:30", "2020-06-15 17:30:00+05:30"}
        };
        int rows = 0;
        int cells = 0;
        int nullRows = 0;
        for (String[] row : TestData.rows("values.tsv")) {
            if (row[1].equals("array-null")) {
                for (int column = 6; column <= 8; column++) {
                    assertNull(TestData.unescape(row[column]), row[0]);
                }
                nullRows++;
                continue;
            }
            if (!row[1].equals("array")) {
                continue;
            }
            Object[] tree = expected.remove(row[0]);
            assertNotNull(tree, "Unknown or duplicate array ID: " + row[0]);
            int dimensions = switch (row[0]) {
                case "array-004", "array-007", "array-009", "array-014", "array-029",
                        "array-036" -> 2;
                case "array-006" -> 3;
                default -> 1;
            };
            char separator = row[0].equals("array-063") ? ';' : ',';
            for (int column = 6; column <= 8; column++) {
                String text = TestData.unescape(row[column]);
                assertNotNull(text, row[0]);
                Object[] cellTree = row[0].equals("array-049") ? zoned[column - 6] : tree;
                assertParsed(text, separator, cellTree, dimensions);
                cells++;
            }
            rows++;
        }
        assertEquals(77, rows);
        assertEquals(231, cells);
        assertEquals(50, nullRows);
        assertTrue(expected.isEmpty(), "Missing array IDs: " + expected.keySet());
    }

    private static void assertSplit(String text, char delimiter, Object... expected) {
        assertArrayEquals(expected, ArrayText.splitElements(text, delimiter), text);
    }

    private static void assertParsed(String text, char delimiter, Object[] expected,
            int dimensions) throws SQLException {
        Object[] actual = ArrayText.parse(text, delimiter);
        assertArrayEquals(expected, actual, text);
        assertEquals(dimensions, ArrayText.dimensions(actual), text);
    }
}
