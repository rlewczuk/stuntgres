package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.nio.charset.StandardCharsets;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class PqResultTest {
    @Test
    void header() {
        PqResult result = fixture();
        assertEquals(2, result.status());
        assertEquals("SELECT 2", result.commandStatus());
        assertEquals("2", result.commandTuples());
        assertEquals(0L, result.oidValue());
        assertEquals(2, result.columnCount());
        assertEquals(2, result.rowCount());
    }

    @Test
    void fields() {
        PqResult result = fixture();
        assertEquals("x", result.fieldName(0));
        assertEquals("y", result.fieldName(1));
        assertEquals(1, result.fieldIndex("y"));
        assertEquals(-1, result.fieldIndex("Y"));
        assertEquals(16384, result.tableOid(0));
        assertEquals(2, result.tableColumn(1));
        assertEquals(23, result.typeOid(0));
        assertEquals(25, result.typeOid(1));
        assertEquals(4, result.typeSize(0));
        assertEquals(-1, result.typeSize(1));
        assertEquals(-1, result.typeModifier(0));
        assertEquals(0, result.format(1));
    }

    @Test
    void values() {
        PqResult result = fixture();
        assertEquals("1", result.string(0, 0));
        assertEquals("one", result.string(0, 1));
        assertEquals("2", result.string(1, 0));
        assertTrue(result.isNull(1, 1));
        assertNull(result.string(1, 1));
        assertNull(result.bytes(1, 1));
        assertEquals(3, result.length(0, 1));
        assertEquals(1, result.offset(0, 1));
        assertEquals(4, result.offset(1, 0));
        assertEquals(0, result.length(1, 1));
        byte[] copy = result.bytes(0, 1);
        assertArrayEquals(utf8("one"), copy);
        copy[0] = 'X';
        assertEquals("one", result.string(0, 1));
        assertEquals(5, result.data().length);
    }

    @Test
    void nullAgainstEmpty() {
        PqResult result = twoCells(new byte[0], new int[] {0, ~0});
        assertFalse(result.isNull(0, 0));
        assertEquals("", result.string(0, 0));
        assertEquals(0, result.bytes(0, 0).length);
        assertTrue(result.isNull(0, 1));
    }

    @Test
    void nullFirst() {
        PqResult result = twoCells(utf8("abc"), new int[] {~0, 3});
        assertTrue(result.isNull(0, 0));
        assertEquals("abc", result.string(0, 1));
        assertEquals(0, result.offset(0, 1));
    }

    @Test
    void outOfRange() {
        PqResult result = fixture();
        assertThrows(IndexOutOfBoundsException.class, () -> result.string(2, 0));
        assertThrows(IndexOutOfBoundsException.class, () -> result.string(0, 2));
        assertThrows(IndexOutOfBoundsException.class, () -> result.fieldName(2));
        assertThrows(IndexOutOfBoundsException.class, () -> result.isNull(-1, 0));
    }

    @Test
    void unsignedOid() {
        PqResult result = new PqResult(1, utf8("INSERT 4294967295 1"), utf8("1"), -1,
                0, 0, new byte[0], new int[0], new byte[0], new int[0], new int[0],
                new byte[0], new byte[0], false);
        assertEquals(4294967295L, result.oidValue());
    }

    @Test
    void describeResult() {
        PqResult result = new PqResult(1, new byte[0], new byte[0], 0,
                0, 0, new byte[0], new int[0], new byte[0], new int[0], new int[] {23, 25},
                new byte[0], new byte[0], false);
        assertEquals(2, result.parameterCount());
        assertEquals(25, result.parameterType(1));
    }

    @Test
    void errorResult() {
        PqResult result = new PqResult(7, new byte[0], new byte[0], 0,
                0, 0, new byte[0], new int[0], new byte[0], new int[0], new int[0],
                utf8("SERROR\0VERROR\0C22012\0Mdivision by zero\0"),
                utf8("ERROR:  division by zero\n"), false);
        assertEquals(7, result.status());
        assertEquals("22012", result.sqlState());
        assertEquals("division by zero", result.errorField(DiagField.MESSAGE_PRIMARY));
        assertNull(result.errorField(DiagField.MESSAGE_HINT));
        assertEquals("ERROR:  division by zero", result.errorMessage());
        PqResult normal = fixture();
        assertNull(normal.sqlState());
        assertEquals("", normal.errorMessage());
    }

    @Test
    void nonBmpAndMalformedText() {
        PqResult nonBmp = singleCell(new byte[] {
                (byte) 0xf0, (byte) 0x9f, (byte) 0x98, (byte) 0x80});
        assertEquals("😀", nonBmp.string(0, 0));
        assertEquals(2, nonBmp.string(0, 0).length());
        PqResult malformed = singleCell(new byte[] {0x63, 0x61, 0x66, (byte) 0xe9});
        assertEquals("caf�", malformed.string(0, 0));
        assertArrayEquals(new byte[] {0x63, 0x61, 0x66, (byte) 0xe9}, malformed.bytes(0, 0));
    }

    @Test
    void suspendedFlag() {
        assertFalse(fixture().suspended());
        PqResult suspended = new PqResult(2, new byte[0], new byte[0], 0, 0, 0, new byte[0],
                new int[0], new byte[0], new int[0], new int[0], new byte[0], new byte[0],
                true);
        assertTrue(suspended.suspended());
    }

    private static PqResult fixture() {
        return new PqResult(2, utf8("SELECT 2"), utf8("2"), 0, 2, 2, utf8("xy"),
                new int[] {1, 16384, 1, 23, 4, -1, 0, 2, 16384, 2, 25, -1, -1, 0},
                utf8("1one2"), new int[] {1, 4, 5, ~5}, new int[0],
                new byte[0], new byte[0], false);
    }

    private static PqResult twoCells(byte[] data, int[] ends) {
        return new PqResult(2, utf8("SELECT 1"), utf8("1"), 0, 2, 1, utf8("xy"),
                new int[] {1, 0, 0, 25, -1, -1, 0, 2, 0, 0, 25, -1, -1, 0},
                data, ends, new int[0], new byte[0], new byte[0], false);
    }

    private static PqResult singleCell(byte[] data) {
        return new PqResult(2, utf8("SELECT 1"), utf8("1"), 0, 1, 1, utf8("x"),
                new int[] {1, 0, 0, 25, -1, -1, 0}, data, new int[] {4}, new int[0],
                new byte[0], new byte[0], false);
    }

    private static byte[] utf8(String text) {
        return text.getBytes(StandardCharsets.UTF_8);
    }
}
