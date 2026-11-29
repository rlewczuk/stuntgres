package org.stuntgres.copy;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.jdbc.PgConnection;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.ByteBufferByteStreamWriter;
import org.stuntgres.util.ByteStreamWriter;

/**
 * Tests the COPY streams against the values recorded from pgjdbc 42.7.13.
 *
 * <p>{@code inputStream} uses P:8-18 and P:29-37; {@code inputCloseEarly} uses
 * P:46-55; {@code inputReadFromCopy} uses P:38-45; {@code delegates} uses P:2-7 and
 * P:56-61; {@code outputStream} uses P:56-73 and P:74-85; {@code outputBuffer} uses
 * P:86-106; {@code outputCloseTwice} uses P:56-73 and P:122-124;
 * {@code outputServerError} uses P:107-121. FD records the same expectations. The
 * input close-early case also records the one difference of this driver:
 * {@code cancelCopy()} drains, so the connection is usable immediately where pgjdbc
 * leaves one result behind (P:52, P:55).
 */
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class CopyStreamsTest {
    private static final String TEXT =
            "1\tone\n2\ttwo\n3\tthree\n4\tfour\n5\tgr\u00fc\u00dfe\n";
    private static final byte[] TEXT_BYTES = TEXT.getBytes(StandardCharsets.UTF_8);
    // The two COPY statements, with the per-method table name substituted.
    private static final String IN_COPY =
            "COPY (SELECT a, b FROM %s ORDER BY a) TO STDOUT";
    private static final String OUT_COPY = "COPY %s FROM STDIN";

    @Test
    void inputStream(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_streams_in (a int, b text)");
            update(connection, "INSERT INTO copy_streams_in (a, b) VALUES "
                    + "(1, 'one'), (2, 'two'), (3, 'three'), (4, 'four'), "
                    + "(5, 'gr\u00fc\u00dfe')");
            String copy = IN_COPY.formatted("copy_streams_in");
            try (PGCopyInputStream stream = new PGCopyInputStream(connection, copy)) {
                assertEquals(0, stream.available()); // P:8
                assertEquals(49, stream.read()); // P:9
                assertEquals(5, stream.available()); // P:10
                assertEquals(9, stream.read()); // P:11
                assertEquals(4, stream.available()); // P:12
                // P:13: the rest of the text after the first two bytes.
                assertEquals("one\n2\ttwo\n3\tthree\n4\tfour\n5\tgr\u00fc\u00dfe\n",
                        new String(allBytes(stream), StandardCharsets.UTF_8));
                assertEquals(0, stream.available()); // P:14
                assertFalse(stream.isActive()); // P:15
                assertEquals(5L, stream.getHandledRowCount()); // P:16
                assertEquals(-1, stream.read()); // P:17
                assertEquals(-1, stream.read()); // P:17
                assertEquals(0, stream.available()); // P:18
            }
            try (PGCopyInputStream stream = new PGCopyInputStream(connection, copy)) {
                byte[] block = new byte[4096];
                // P:29-30: one block read returns the whole 37-byte text.
                assertEquals(37, stream.read(block)); // P:29
                assertArrayEquals(TEXT_BYTES, Arrays.copyOf(block, 37)); // P:30
                assertEquals(0, stream.available()); // P:31
                assertEquals(-1, stream.read(block)); // P:32
                assertEquals(-1, stream.read(block)); // P:33
            }
            try (PGCopyInputStream stream = new PGCopyInputStream(connection, copy)) {
                byte[] block = new byte[4];
                // P:34-37: a partial block leaves the rest of the row available.
                assertEquals(4, stream.read(block)); // P:34
                assertArrayEquals("1\ton".getBytes(StandardCharsets.UTF_8), block); // P:35
                assertEquals(2, stream.available()); // P:36
                assertEquals(0, stream.read(block, 0, 0)); // P:37
            }
        }
    }

    @Test
    void inputCloseEarly(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_streams_close (a int, b text)");
            update(connection, "INSERT INTO copy_streams_close (a, b) VALUES "
                    + "(1, 'one'), (2, 'two'), (3, 'three'), (4, 'four'), "
                    + "(5, 'gr\u00fc\u00dfe')");
            String copy = IN_COPY.formatted("copy_streams_close");
            PGCopyInputStream stream = new PGCopyInputStream(connection, copy);
            assertEquals(49, stream.read()); // P:47
            assertTrue(stream.isActive()); // P:48
            stream.close(); // P:49
            assertFalse(stream.isActive()); // P:50
            stream.close(); // P:51
            // P:22-23: the stream methods refuse use after close.
            assertThrows(IOException.class, () -> stream.read());
            assertThrows(IOException.class, () -> stream.available());
            // D2: the CopyOperation delegates keep answering after close.
            assertEquals(0, stream.getFormat()); // FD:22
            assertEquals(-1L, stream.getHandledRowCount()); // FD:31
            // This driver drains in cancelCopy; pgjdbc fails one statement 02000 (P:52).
            assertEquals("1", queryString(connection, "SELECT 1")); // FD:32
            assertEquals("5", queryString(connection,
                    "SELECT count(*) FROM copy_streams_close")); // P:53

            PGCopyInputStream beforeRead = new PGCopyInputStream(connection, copy);
            beforeRead.close(); // P:55
            assertEquals("1", queryString(connection, "SELECT 1")); // FD:32
            assertEquals("5", queryString(connection,
                    "SELECT count(*) FROM copy_streams_close")); // P:53
        }
    }

    @Test
    void inputReadFromCopy(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_streams_rfc (a int, b text)");
            update(connection, "INSERT INTO copy_streams_rfc (a, b) VALUES "
                    + "(1, 'one'), (2, 'two'), (3, 'three'), (4, 'four'), "
                    + "(5, 'gr\u00fc\u00dfe')");
            String copy = IN_COPY.formatted("copy_streams_rfc");
            try (PGCopyInputStream stream = new PGCopyInputStream(connection, copy)) {
                assertEquals(49, stream.read()); // P:39
                // P:40: the rest of the current row, without its first byte.
                assertArrayEquals("\tone\n".getBytes(StandardCharsets.UTF_8),
                        stream.readFromCopy());
                assertEquals(0, stream.available()); // P:41
                assertEquals(50, stream.read()); // P:42
                // P:43 and F:88-90: the boolean form ignores the flag.
                assertArrayEquals("\ttwo\n".getBytes(StandardCharsets.UTF_8),
                        stream.readFromCopy(true)); // P:43
                // P:44: the remaining three rows follow the second chunk.
                assertEquals("3\tthree\n4\tfour\n5\tgr\u00fc\u00dfe\n",
                        new String(allBytes(stream), StandardCharsets.UTF_8));
                assertEquals(5L, stream.getHandledRowCount()); // P:45
            }
        }
    }

    @Test
    void delegates(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_streams_deleg_in (a int, b text)");
            update(connection, "INSERT INTO copy_streams_deleg_in (a, b) VALUES "
                    + "(1, 'one'), (2, 'two'), (3, 'three'), (4, 'four'), "
                    + "(5, 'gr\u00fc\u00dfe')");
            update(connection, "CREATE TABLE copy_streams_deleg_out (a int, b text)");
            String inCopy = IN_COPY.formatted("copy_streams_deleg_in");
            String outCopy = OUT_COPY.formatted("copy_streams_deleg_out");

            PGCopyInputStream inStream =
                    new PGCopyInputStream(connection.getCopyAPI().copyOut(inCopy));
            // P:2-7: the CopyOut delegates answer before the first read.
            assertEquals(0, inStream.getFormat()); // P:2
            assertEquals(2, inStream.getFieldCount()); // P:3
            assertEquals(0, inStream.getFieldFormat(0)); // P:4
            assertEquals(0, inStream.getFieldFormat(1)); // P:5
            assertTrue(inStream.isActive()); // P:6
            assertEquals(-1L, inStream.getHandledRowCount()); // P:7
            inStream.close();

            PGCopyOutputStream outStream = new PGCopyOutputStream(connection, outCopy);
            // P:57-61: the CopyIn delegates answer before the first write.
            assertEquals(0, outStream.getFormat()); // P:57
            assertEquals(2, outStream.getFieldCount()); // P:58
            assertEquals(0, outStream.getFieldFormat(0)); // P:59
            assertTrue(outStream.isActive()); // P:60
            assertEquals(-1L, outStream.getHandledRowCount()); // P:61
            outStream.close();
        }
    }

    @Test
    void outputStream(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_streams_out_byte (a int, b text)");
            PGCopyOutputStream byteStream = new PGCopyOutputStream(connection,
                    OUT_COPY.formatted("copy_streams_out_byte"), 8);
            // P:62-63: buffered writes stay invisible and the count is unknown.
            for (byte value : TEXT_BYTES) {
                byteStream.write(value & 0xFF);
            }
            assertTrue(byteStream.isActive()); // P:62
            assertEquals(-1L, byteStream.getHandledRowCount()); // P:63
            byteStream.close(); // P:64
            // P:65, P:70: close stores every row.
            assertFalse(byteStream.isActive()); // P:65
            assertEquals(5L, byteStream.getHandledRowCount()); // FD:42
            assertEquals(fiveRows(), rows(connection,
                    "SELECT a, b FROM copy_streams_out_byte ORDER BY a")); // P:70

            update(connection, "CREATE TABLE copy_streams_out_block (a int, b text)");
            PGCopyOutputStream blockStream = new PGCopyOutputStream(connection,
                    OUT_COPY.formatted("copy_streams_out_block"));
            // P:74-85: block writes use the default buffer.
            blockStream.write(TEXT_BYTES, 0, 6);
            blockStream.write(Arrays.copyOfRange(TEXT_BYTES, 6, TEXT_BYTES.length));
            blockStream.close();
            assertEquals(fiveRows(), rows(connection,
                    "SELECT a, b FROM copy_streams_out_block ORDER BY a")); // P:84
        }
    }

    @Test
    void outputBuffer(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect();
                PgConnection other = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_streams_out_buffer (a int, b text)");
            PGCopyOutputStream stream = new PGCopyOutputStream(connection,
                    OUT_COPY.formatted("copy_streams_out_buffer"), 8);
            // P:87-90: a partial row stays in the buffer.
            stream.write("1\to".getBytes(StandardCharsets.UTF_8));
            assertEquals(-1L, stream.getHandledRowCount()); // P:87
            assertTrue(stream.isActive()); // P:88
            assertEquals("0", queryString(other,
                    "SELECT count(*) FROM copy_streams_out_buffer")); // P:89
            stream.write("ne\n2\ttw".getBytes(StandardCharsets.UTF_8));
            stream.write("o\n".getBytes(StandardCharsets.UTF_8));
            stream.close(); // P:93
            assertEquals("2", queryString(connection,
                    "SELECT count(*) FROM copy_streams_out_buffer")); // P:94
            assertEquals(List.of(List.of("1", "one"), List.of("2", "two")),
                    rows(connection,
                            "SELECT a, b FROM copy_streams_out_buffer ORDER BY a")); // P:94

            update(connection, "CREATE TABLE copy_streams_out_flush (a int, b text)");
            PGCopyOutputStream flushed = new PGCopyOutputStream(connection,
                    OUT_COPY.formatted("copy_streams_out_flush"), 16);
            // P:95-99: flush sends the buffer but leaves the copy open.
            flushed.write("1\tone\n".getBytes(StandardCharsets.UTF_8));
            flushed.flush(); // P:95
            assertEquals(-1L, flushed.getHandledRowCount()); // P:96
            assertTrue(flushed.isActive()); // P:97
            assertEquals("0", queryString(other,
                    "SELECT count(*) FROM copy_streams_out_flush")); // P:98
            flushed.write("2\ttwo\n".getBytes(StandardCharsets.UTF_8));
            flushed.close();
            assertEquals("2", queryString(connection,
                    "SELECT count(*) FROM copy_streams_out_flush")); // P:101

            update(connection, "CREATE TABLE copy_streams_out_end (a int, b text)");
            PGCopyOutputStream ended = new PGCopyOutputStream(connection,
                    OUT_COPY.formatted("copy_streams_out_end"), 16);
            ended.write("1\tone\n2\ttwo\n".getBytes(StandardCharsets.UTF_8));
            // P:75-83: endCopy ends the copy; a later flush fails on the operation.
            assertEquals(2L, ended.endCopy()); // P:75
            assertFalse(ended.isActive()); // P:76
            assertEquals(2L, ended.getHandledRowCount()); // P:77
            assertEquals("2", queryString(connection,
                    "SELECT count(*) FROM copy_streams_out_end")); // P:78
            ended.write('x'); // P:80
            IOException failure = assertThrows(IOException.class, ended::flush); // P:81
            assertEquals("55000", sqlStateOfCause(failure)); // P:81
            ended.close(); // P:82
            assertEquals("2", queryString(connection,
                    "SELECT count(*) FROM copy_streams_out_end")); // P:101
        }
    }

    @Test
    void outputCloseTwice(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_streams_out_twice (a int, b text)");
            String copy = OUT_COPY.formatted("copy_streams_out_twice");
            PGCopyOutputStream stream =
                    new PGCopyOutputStream(connection.getCopyAPI().copyIn(copy));
            // P:123-124: the byte range is checked before anything is buffered.
            assertThrows(IOException.class, () -> stream.write(-1)); // P:123
            assertThrows(IOException.class, () -> stream.write(256)); // P:124
            stream.write("1\tone\n".getBytes(StandardCharsets.UTF_8));
            stream.close();
            assertFalse(stream.isActive()); // FD:42
            stream.close(); // P:67
            // P:72-73: the stream methods refuse use after close.
            assertThrows(IOException.class, () -> stream.write('x'));
            assertThrows(IOException.class, () -> stream.write(new byte[] {1}));
            assertThrows(IOException.class, () -> stream.flush());
            // D2: the CopyOperation delegates keep answering after close.
            assertEquals(0, stream.getFormat()); // P:57
            assertEquals(1L, stream.getHandledRowCount()); // FD:42
            assertEquals("1", queryString(connection,
                    "SELECT count(*) FROM copy_streams_out_twice")); // FD:42
            assertEquals(List.of(List.of("1", "one")),
                    rows(connection, "SELECT a, b FROM copy_streams_out_twice")); // FD:42
        }
    }

    @Test
    void outputServerError(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_streams_out_error (a int, b text)");
            PGCopyOutputStream malformed = new PGCopyOutputStream(connection,
                    OUT_COPY.formatted("copy_streams_out_error"), 64);
            // P:108-109: the write itself succeeds; the server answers at the end.
            malformed.write("x\tbad\n".getBytes(StandardCharsets.UTF_8));
            assertTrue(malformed.isActive()); // P:109
            IOException failure = assertThrows(IOException.class, malformed::close); // P:110
            assertEquals("22P02", sqlStateOfCause(failure)); // P:110
            assertFalse(malformed.isActive()); // P:112
            // P:113-117: the connection stays usable and no row is stored.
            assertEquals("1", queryString(connection, "SELECT 1")); // P:113
            assertEquals("0", queryString(connection,
                    "SELECT count(*) FROM copy_streams_out_error")); // P:115
            malformed.close(); // P:117

            update(connection, "CREATE TABLE copy_streams_out_error2 (a int, b text)");
            PGCopyOutputStream overflow = new PGCopyOutputStream(connection,
                    OUT_COPY.formatted("copy_streams_out_error2"), 2);
            // P:118-120: the first row is sent early; close reports the server error.
            overflow.write("x\n".getBytes(StandardCharsets.UTF_8));
            overflow.write("y\n".getBytes(StandardCharsets.UTF_8));
            IOException overflowFailure =
                    assertThrows(IOException.class, overflow::close); // P:120
            assertEquals("22P02", sqlStateOfCause(overflowFailure)); // P:120
            assertEquals("1", queryString(connection, "SELECT 1")); // FD:50
        }
    }

    @Test
    void outputBufferClientSide() throws SQLException, IOException {
        RecordingCopyIn copy = new RecordingCopyIn();
        PGCopyOutputStream stream = new PGCopyOutputStream(copy, 8);
        byte[] first = "abc".getBytes(StandardCharsets.UTF_8);
        byte[] six = "defghi".getBytes(StandardCharsets.UTF_8);
        byte[] two = "jk".getBytes(StandardCharsets.UTF_8);
        byte[] eight = "klmnopqr".getBytes(StandardCharsets.UTF_8);
        byte[] large = "0123456789AB".getBytes(StandardCharsets.UTF_8);
        byte[] writerBytes = "uv".getBytes(StandardCharsets.UTF_8);
        byte[] finalTwo = "wx".getBytes(StandardCharsets.UTF_8);

        // Three bytes fit; the fake sees nothing.
        stream.write(first);
        assertEquals(0, copy.writes.size());
        // Six more do not fit the remaining five; only the first three are sent.
        stream.write(six);
        assertEquals(1, copy.writes.size());
        assertArrayEquals(first, copy.writes.get(0));
        // Two more fit in the remaining two bytes; still buffered.
        stream.write(two);
        assertEquals(1, copy.writes.size());

        // Twelve bytes outgrow the eight buffered bytes: send the full buffer,
        // then pass the range through directly.
        stream.write(large);
        assertEquals(3, copy.writes.size());
        assertArrayEquals("defghijk".getBytes(StandardCharsets.UTF_8),
                copy.writes.get(1));
        assertArrayEquals(large, copy.writes.get(2));

        // A zero-length range on an empty buffer makes no call.
        stream.write(large, 0, 0);
        assertEquals(3, copy.writes.size());

        // Flush sends the buffered bytes before calling flushCopy.
        stream.write(eight);
        stream.flush();
        assertEquals(4, copy.writes.size());
        assertArrayEquals(eight, copy.writes.get(3));
        assertEquals(1, copy.flushCount);
        assertEquals(List.of("range", "flush"),
                copy.order.subList(copy.order.size() - 2, copy.order.size()));
        // Flushing an empty buffer still sends a zero-length range.
        stream.flush();
        assertEquals(5, copy.writes.size());
        assertEquals(0, copy.writes.get(4).length);
        assertEquals(2, copy.flushCount);
        assertEquals(List.of("range", "flush"),
                copy.order.subList(copy.order.size() - 2, copy.order.size()));

        // The buffered bytes go out before the payload writer is consumed.
        stream.write(two);
        ByteStreamWriter payload = new ByteBufferByteStreamWriter(
                ByteBuffer.wrap(writerBytes));
        stream.writeToCopy(payload);
        assertEquals(6, copy.writes.size());
        assertArrayEquals(two, copy.writes.get(5));
        assertEquals(1, copy.streamWrites.size());
        assertArrayEquals(writerBytes, copy.streamWrites.get(0));
        assertEquals(List.of("range", "stream"),
                copy.order.subList(copy.order.size() - 2, copy.order.size()));

        // close() sends the remaining bytes and ends the copy exactly once.
        stream.write(finalTwo);
        stream.close();
        assertEquals(7, copy.writes.size());
        assertArrayEquals(finalTwo, copy.writes.get(6));
        assertEquals(1, copy.endCount);
        assertEquals(List.of("range", "end"),
                copy.order.subList(copy.order.size() - 2, copy.order.size()));
        assertFalse(stream.isActive());
        stream.close();
        assertEquals(1, copy.endCount);

        // D2: cancelCopy remains a delegate after close.
        stream.cancelCopy();
        assertEquals(1, copy.cancelCount);
    }

    private static final class RecordingCopyIn implements CopyIn {
        private final List<byte[]> writes = new ArrayList<>();
        private final List<byte[]> streamWrites = new ArrayList<>();
        private final List<String> order = new ArrayList<>();
        private int flushCount;
        private int endCount;
        private int cancelCount;

        @Override
        public int getFieldCount() {
            return 2;
        }

        @Override
        public int getFormat() {
            return 0;
        }

        @Override
        public int getFieldFormat(int field) {
            return 0;
        }

        @Override
        public boolean isActive() {
            return true;
        }

        @Override
        public long getHandledRowCount() {
            return -1;
        }

        @Override
        public void cancelCopy() {
            cancelCount++;
            order.add("cancel");
        }

        @Override
        public void writeToCopy(byte[] buf, int off, int siz) {
            writes.add(Arrays.copyOfRange(buf, off, off + siz));
            order.add("range");
        }

        @Override
        public void writeToCopy(ByteStreamWriter from) {
            ByteArrayOutputStream bytes = new ByteArrayOutputStream();
            try {
                from.writeTo(() -> bytes);
            } catch (IOException problem) {
                throw new AssertionError(problem);
            }
            streamWrites.add(bytes.toByteArray());
            order.add("stream");
        }

        @Override
        public void flushCopy() {
            flushCount++;
            order.add("flush");
        }

        @Override
        public long endCopy() {
            endCount++;
            order.add("end");
            return 2;
        }
    }

    private static byte[] allBytes(InputStream stream) throws IOException {
        ByteArrayOutputStream collected = new ByteArrayOutputStream();
        int value;
        while ((value = stream.read()) != -1) {
            collected.write(value);
        }
        return collected.toByteArray();
    }

    private static String sqlStateOfCause(Throwable failure) {
        Throwable cause = failure.getCause();
        return cause instanceof SQLException exception ? exception.getSQLState() : null;
    }

    private static List<List<String>> fiveRows() {
        return List.of(
                List.of("1", "one"),
                List.of("2", "two"),
                List.of("3", "three"),
                List.of("4", "four"),
                List.of("5", "gr\u00fc\u00dfe"));
    }
}