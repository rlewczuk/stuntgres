package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrowsExactly;

import java.io.IOException;
import java.io.InputStream;
import java.io.Reader;
import java.io.StringReader;
import java.nio.charset.StandardCharsets;
import java.sql.SQLException;
import java.util.Arrays;
import java.util.TimeZone;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

@UnitTest
class StreamSettersTest {
    // JDBC-TYPES §8.6 / set.tsv: recorded pgjdbc 42.7.13, PostgreSQL 18.6 calls to
    // PreparedStatement.setAsciiStream/setUnicodeStream/setCharacterStream/setBinaryStream.
    @Test
    void ascii() throws SQLException {
        for (boolean unspecified : new boolean[] {false, true}) {
            ConversionContext context = ctx(unspecified);
            int[] lengths = {3, 2, 5, 0};
            String[] texts = {"abc", "ab", "abc", ""};
            for (int i = 0; i < lengths.length; i++) {
                assertParam(1043, texts[i],
                        StreamSetters.setAsciiStream(new Input("abc"), lengths[i], context));
            }
            badLength(-1, () -> StreamSetters.setAsciiStream(new Input("abc"), -1, context));
            assertParam(unspecified ? 0 : 1043, null,
                    StreamSetters.setAsciiStream(null, 3, context));
        }
    }

    @Test
    void unicode() throws SQLException {
        for (boolean unspecified : new boolean[] {false, true}) {
            assertParam(1043, "aé€", StreamSetters.setUnicodeStream(
                    new Input("aé€😀"), 3, ctx(unspecified)));
        }
    }

    @Test
    void characters() throws SQLException {
        for (boolean unspecified : new boolean[] {false, true}) {
            ConversionContext context = ctx(unspecified);
            int oid = unspecified ? 0 : 1043;
            assertParam(oid, "ab", StreamSetters.setCharacterStream(
                    new StringReader("abc"), 2, context));
            assertParam(oid, "abc", StreamSetters.setCharacterStream(
                    new StringReader("abc"), 5, context));
            badLength(-1, () -> StreamSetters.setCharacterStream(
                    new StringReader("abc"), -1, context));
            assertParam(25, "abc", StreamSetters.setCharacterStream(
                    new StringReader("abc"), context));
            assertParam(oid, null, StreamSetters.setCharacterStream(null, 2, context));
            assertParam(oid, null, StreamSetters.setCharacterStream(null, context));
        }
    }

    @Test
    void binary() throws SQLException {
        int[] lengths = {-1, 3, 2, 0};
        String[] texts = {"\\x616263", "\\x616263", "\\x6162", "\\x"};
        for (int i = 0; i < lengths.length; i++) {
            assertParam(17, texts[i],
                    StreamSetters.setBinaryStream(new Input("abc"), lengths[i]));
        }
        badLength(5, () -> StreamSetters.setBinaryStream(new Input("abc"), 5));
        badLength(-2, () -> StreamSetters.setBinaryStream(new Input("abc"), -2));
        assertParam(17, null, StreamSetters.setBinaryStream(null, 3));
    }

    @Test
    void shortReads() throws SQLException, IOException {
        int[] lengths = {3, 2, -1};
        String[] texts = {"\\x616263", "\\x6162", "\\x616263"};
        int[] next = {-1, 'c', -1};
        for (int i = 0; i < lengths.length; i++) {
            Input input = new Input("abc");
            assertParam(17, texts[i], StreamSetters.setBinaryStream(input, lengths[i]));
            assertEquals(next[i], input.read());
            assertFalse(input.closed);
        }
        Input shortInput = new Input("abc");
        badLength(5, () -> StreamSetters.setBinaryStream(shortInput, 5));
        assertEquals(-1, shortInput.read());
        assertFalse(shortInput.closed);
        Characters bounded = new Characters(new char[] {'a', 'b', 'c'}, -1);
        assertParam(1043, "ab", StreamSetters.setCharacterStream(bounded, 2, ctx(false)));
        assertEquals('c', bounded.read());
        assertFalse(bounded.closed);
        Characters unbounded = new Characters(new char[] {'a', 'b', 'c'}, -1);
        assertParam(25, "abc", StreamSetters.setCharacterStream(unbounded, ctx(false)));
        assertEquals(-1, unbounded.read());
        assertFalse(unbounded.closed);
        Input ascii = new Input("abc");
        assertParam(1043, "abc", StreamSetters.setAsciiStream(ascii, 3, ctx(false)));
        assertFalse(ascii.closed);
        Input unicode = new Input("aé€😀");
        ParamValue value = StreamSetters.setUnicodeStream(unicode, 5, ctx(false));
        assertParam(1043, "aé€😀", value);
        assertArrayEquals(new byte[] {0x61, (byte) 0xc3, (byte) 0xa9, (byte) 0xe2,
                (byte) 0x82, (byte) 0xac, (byte) 0xf0, (byte) 0x9f, (byte) 0x98,
                (byte) 0x80}, value.bytes());
        assertFalse(unicode.closed);
    }

    @Test
    void ioFailures() {
        // Preserved project draft contract: eager failure, 99999 and the original cause.
        // This is not a new pgjdbc observation or an unbounded-path 58030 expectation.
        Input ascii = new Input(new byte[] {0x61}, 0);
        ioFailure(ascii.failure, () -> StreamSetters.setAsciiStream(ascii, 2, ctx(false)));
        assertFalse(ascii.closed);
        Input unicode = new Input(new byte[] {0x61}, 0);
        ioFailure(unicode.failure,
                () -> StreamSetters.setUnicodeStream(unicode, 2, ctx(false)));
        assertFalse(unicode.closed);
        for (boolean bounded : new boolean[] {true, false}) {
            Characters reader = new Characters(new char[] {'a'}, 1);
            ioFailure(reader.failure, () -> {
                if (bounded) {
                    StreamSetters.setCharacterStream(reader, 2, ctx(false));
                } else {
                    StreamSetters.setCharacterStream(reader, ctx(false));
                }
            });
            assertFalse(reader.closed);
            Input binary = new Input(new byte[] {0x61}, 1);
            ioFailure(binary.failure,
                    () -> StreamSetters.setBinaryStream(binary, bounded ? 2 : -1));
            assertFalse(binary.closed);
        }
    }

    @Test
    void ownershipAndEncoding() throws SQLException {
        Input unicode = new Input("aé€😀");
        ParamValue text = StreamSetters.setUnicodeStream(unicode, 5, ctx(false));
        Arrays.fill(unicode.data, (byte) 'z');
        assertOwned(1043, "aé€😀", 0, new byte[] {0x61, (byte) 0xc3, (byte) 0xa9,
                (byte) 0xe2, (byte) 0x82, (byte) 0xac, (byte) 0xf0, (byte) 0x9f,
                (byte) 0x98, (byte) 0x80}, text);
        assertFalse(unicode.closed);
        Characters reader = new Characters(new char[] {'a', 0, 'b'}, -1);
        ParamValue nul = StreamSetters.setCharacterStream(reader, 3, ctx(false));
        Arrays.fill(reader.data, 'z');
        assertOwned(1043, "a\0b", 1, new byte[] {0x61, 0, 0x62}, nul);
        assertFalse(reader.closed);
        Input binary = new Input(new byte[] {0x61, 0, (byte) 0xff}, -1);
        ParamValue bytes = StreamSetters.setBinaryStream(binary, 3);
        Arrays.fill(binary.data, (byte) 'z');
        assertOwned(17, "\\x6100ff", 0,
                new byte[] {0x5c, 0x78, 0x36, 0x31, 0x30, 0x30, 0x66, 0x66}, bytes);
        assertFalse(binary.closed);
    }

    @Test
    void lengthPrecedence() throws SQLException {
        for (boolean unspecified : new boolean[] {false, true}) {
            ConversionContext context = ctx(unspecified);
            int oid = unspecified ? 0 : 1043;
            assertParam(oid, null, StreamSetters.setAsciiStream(null, -1, context));
            assertParam(oid, null, StreamSetters.setUnicodeStream(null, -1, context));
            assertParam(oid, null, StreamSetters.setCharacterStream(null, -1, context));
            assertParam(oid, null, StreamSetters.setCharacterStream(null, context));
            assertParam(17, null, StreamSetters.setBinaryStream(null, -2));
            assertParam(17, null, StreamSetters.setBinaryStream(null, 2147483648L));
            Input ascii = new Input(new byte[0], 0);
            badLength(-1, () -> StreamSetters.setAsciiStream(ascii, -1, context));
            assertParam(1043, "", StreamSetters.setAsciiStream(ascii, 0, context));
            assertFalse(ascii.closed);
            Input unicode = new Input(new byte[0], 0);
            badLength(-1, () -> StreamSetters.setUnicodeStream(unicode, -1, context));
            assertParam(1043, "", StreamSetters.setUnicodeStream(unicode, 0, context));
            assertFalse(unicode.closed);
            Characters reader = new Characters(new char[0], 0);
            badLength(-1, () -> StreamSetters.setCharacterStream(reader, -1, context));
            assertParam(oid, "", StreamSetters.setCharacterStream(reader, 0, context));
            assertFalse(reader.closed);
            Input binary = new Input(new byte[0], 0);
            badLength(-2, () -> StreamSetters.setBinaryStream(binary, -2));
            // Explicit design contract is 22023, not pgjdbc's oversized-length 42820.
            badLength(2147483648L,
                    () -> StreamSetters.setBinaryStream(binary, 2147483648L));
            assertParam(17, "\\x", StreamSetters.setBinaryStream(binary, 0));
            assertArrayEquals(new byte[] {0x5c, 0x78},
                    StreamSetters.setBinaryStream(binary, 0).bytes());
            assertFalse(binary.closed);
        }
    }

    private static void assertParam(int oid, String text, ParamValue value) {
        assertEquals(oid, value.oid());
        assertEquals(text, value.text());
        if (text == null) {
            assertNull(value.bytes());
        } else if (text.isEmpty()) {
            assertArrayEquals(new byte[0], value.bytes());
        }
    }

    private static void assertOwned(int oid, String text, int format, byte[] expected,
            ParamValue value) {
        assertParam(oid, text, value);
        assertEquals(format, value.format());
        byte[] first = value.bytes();
        assertArrayEquals(expected, first);
        first[0] = 0;
        byte[] later = value.bytes();
        assertNotSame(first, later);
        assertArrayEquals(expected, later);
        assertParam(oid, text, value);
        assertEquals(format, value.format());
    }

    private static void badLength(long length, Executable action) {
        PSQLException error = assertThrowsExactly(PSQLException.class, action);
        assertEquals("22023", error.getSQLState());
        assertEquals("The stream length " + length + " is not valid.", error.getMessage());
    }

    private static void ioFailure(IOException cause, Executable action) {
        PSQLException error = assertThrowsExactly(PSQLException.class, action);
        assertEquals("99999", error.getSQLState());
        assertEquals("The stream of a parameter cannot be read.", error.getMessage());
        assertSame(cause, error.getCause());
    }

    private static ConversionContext ctx(boolean unspecified) {
        TypeLookup lookup = new TypeLookup() {
            @Override
            public PgType byOid(int oid) {
                return null;
            }

            @Override
            public int oidByName(String name) {
                return "mood".equals(name) ? 16500 : 0;
            }

            @Override
            public int arrayOidByElementName(String name) {
                return 0;
            }
        };
        return new ConversionContext(TimeZone.getTimeZone("UTC"), lookup, unspecified, false);
    }

    private static final class Input extends InputStream {
        private final byte[] data;
        private final int failAt;
        private final IOException failure = new IOException("read failed");
        private int position;
        private boolean closed;

        private Input(String text) {
            this(text.getBytes(StandardCharsets.UTF_8), -1);
        }

        private Input(byte[] data, int failAt) {
            this.data = data;
            this.failAt = failAt;
        }

        @Override
        public int read() throws IOException {
            if (failAt >= 0 && position >= failAt) {
                throw failure;
            }
            return position == data.length ? -1 : data[position++] & 0xff;
        }

        @Override
        public int read(byte[] buffer, int offset, int length) throws IOException {
            if (length == 0) {
                return 0;
            }
            int value = read();
            if (value < 0) {
                return -1;
            }
            buffer[offset] = (byte) value;
            return 1;
        }

        @Override
        public void close() {
            closed = true;
        }
    }

    private static final class Characters extends Reader {
        private final char[] data;
        private final int failAt;
        private final IOException failure = new IOException("read failed");
        private int position;
        private boolean closed;

        private Characters(char[] data, int failAt) {
            this.data = data;
            this.failAt = failAt;
        }

        @Override
        public int read(char[] buffer, int offset, int length) throws IOException {
            if (length == 0) {
                return 0;
            }
            if (failAt >= 0 && position >= failAt) {
                throw failure;
            }
            if (position == data.length) {
                return -1;
            }
            buffer[offset] = data[position++];
            return 1;
        }

        @Override
        public void close() {
            closed = true;
        }
    }
}
