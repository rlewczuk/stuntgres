package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.math.BigDecimal;
import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

@UnitTest
class NumberTextTest {
    @Test
    void booleans() throws SQLException {
        for (String text : new String[] {"1", "true", "T", " yes ", "Y", "ON"}) {
            assertTrue(BooleanText.parse(text), text);
        }
        for (String text : new String[] {"0", "FALSE", "f", "no", "n", "off"}) {
            assertFalse(BooleanText.parse(text), text);
        }
        for (String text : new String[] {"2", "1.0", "", "tr"}) {
            assertError("42846", () -> BooleanText.parse(text));
        }
        for (Object value : new Object[] {
                Boolean.TRUE, "t", '1', 'T', 'y', 1, 1.0d, BigDecimal.ONE}) {
            assertTrue(BooleanText.of(value));
        }
        for (Object value : new Object[] {'0', 'n', 0L}) {
            assertFalse(BooleanText.of(value));
        }
        PSQLException error = assertError("42846", () -> BooleanText.of(2));
        assertEquals("Cannot convert the value \"2\" to boolean.", error.getMessage());
        for (Object value : new Object[] {'x', new Object()}) {
            assertError("42846", () -> BooleanText.of(value));
        }
    }

    @Test
    void plainInteger() {
        assertEquals(Long.valueOf(123), NumberText.plainInteger("123", -128, 127));
        assertEquals(Long.valueOf(1), NumberText.plainInteger("1.9", -128, 127));
        assertEquals(Long.valueOf(0), NumberText.plainInteger("-0.5", -128, 127));
        assertEquals(Long.valueOf(0), NumberText.plainInteger("-", -128, 127));
        for (String text : new String[] {
                "", ".", "-.", "1e3", " 1", "128", "9223372036854775808"}) {
            assertNull(NumberText.plainInteger(text, -128, 127), text);
        }
        assertEquals(Long.valueOf(Long.MIN_VALUE),
                NumberText.plainInteger("-9223372036854775808", Long.MIN_VALUE, Long.MAX_VALUE));
    }

    @Test
    void withoutCurrency() {
        assertEquals("1.50", NumberText.withoutCurrency("$1.50"));
        assertEquals("-1.50", NumberText.withoutCurrency("-$1.50"));
        assertEquals("-1.50", NumberText.withoutCurrency("($1.50)"));
        for (String text : new String[] {"1.50", "-1.50", "$", ""}) {
            assertEquals(text, NumberText.withoutCurrency(text));
        }
    }

    @Test
    void integer() throws SQLException {
        assertEquals(42L, NumberText.integer(" 42 ", -128, 127, "byte"));
        assertEquals(3L, NumberText.integer("3.99", -128, 127, "byte"));
        assertEquals(-100L, NumberText.integer("-1e2", -128, 127, "byte"));
        for (String text : new String[] {"128", "abc", ""}) {
            assertError("22003", () -> NumberText.integer(text, -128, 127, "byte"));
        }
        PSQLException error = assertError("22003",
                () -> NumberText.integer("abc", -128, 127, "int"));
        assertEquals("Cannot read the value \"abc\" as int.", error.getMessage());
    }

    @Test
    void decimal() throws SQLException {
        assertEquals(new BigDecimal("1.50"), NumberText.decimal(" 1.50 "));
        assertEquals(new BigDecimal("1E+2"), NumberText.decimal("1e2"));
        assertError("22003", () -> NumberText.decimal("NaN"));
        assertEquals(1.5f, NumberText.real("1.5"));
        assertTrue(Float.isNaN(NumberText.real("NaN")));
        assertEquals(Double.NEGATIVE_INFINITY, NumberText.doublePrecision("-Infinity"));
        assertError("22003", () -> NumberText.doublePrecision("1,5"));
    }

    @Test
    void scalarBoundaries() throws SQLException {
        // Historical pgjdbc ResultSet.getLong: int8-004/int8-005 and money-004.
        assertEquals(Long.valueOf(Long.MAX_VALUE),
                NumberText.plainInteger("9223372036854775807", Long.MIN_VALUE, Long.MAX_VALUE));
        assertEquals(Long.MAX_VALUE,
                NumberText.integer("9223372036854775807", Long.MIN_VALUE, Long.MAX_VALUE, "long"));
        assertEquals(Long.MIN_VALUE,
                NumberText.integer("-9223372036854775808", Long.MIN_VALUE, Long.MAX_VALUE, "long"));
        assertEquals("1,234,567.89", NumberText.withoutCurrency("$1,234,567.89"));
        assertError("22003", () -> NumberText.integer(
                "1,234,567.89", Long.MIN_VALUE, Long.MAX_VALUE, "long"));
    }

    @Test
    void byteaOwnedContract() throws SQLException {
        assertArrayEquals(new byte[] {(byte) 0xde, (byte) 0xad, 0x00, 0x41},
                ByteaText.decode("\\xdead0041"));
        assertArrayEquals(new byte[] {(byte) 0xde, (byte) 0xad}, ByteaText.decode("\\xDEAD"));
        assertArrayEquals(new byte[0], ByteaText.decode("\\x"));
        assertArrayEquals(new byte[] {0x61, 0x00, 0x5c, (byte) 0xff, 0x62},
                ByteaText.decode("a\\000\\\\\\377b"));
        assertEquals("\\x00ff41", ByteaText.encode(new byte[] {0x00, (byte) 0xff, 0x41}));
        assertEquals("\\x", ByteaText.encode(new byte[0]));
        PSQLException error = assertError("22023", () -> ByteaText.decode("\\xabc"));
        assertEquals("The bytea value \"\\xabc\" is not valid hex text.", error.getMessage());
        assertError("22023", () -> ByteaText.decode("\\xzz"));
    }

    private static PSQLException assertError(String state, Executable action) {
        PSQLException error = assertThrows(PSQLException.class, action);
        assertEquals(PSQLException.class, error.getClass());
        assertEquals(state, error.getSQLState());
        return error;
    }
}
