package org.stuntgres.copy;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.Reader;
import java.io.StringReader;
import java.io.StringWriter;
import java.io.Writer;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.sql.SQLException;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.jdbc.PgConnection;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.ByteBufferByteStreamWriter;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class CopyManagerTest {
    @Test
    void getCopyAPI(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            // pgjdbc 42.7.13: getCopyAPI returns a non-null manager (P:2).
            CopyManager first = connection.getCopyAPI();
            CopyManager second = connection.getCopyAPI();
            assertNotNull(first);
            assertNotNull(second);
            // Design 7.3: every call creates a new manager, not a cached one.
            assertNotSame(first, second);
            // pgjdbc 42.7.13: the public constructor also yields a manager (P:3).
            assertNotNull(new CopyManager((BaseConnection) connection));
        }
    }

    @Test
    void copyInReader(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_manager_in_reader (a int, b text)");
            // pgjdbc 42.7.13: copyIn returns the command tag's row count (P:5).
            long copied = connection.getCopyAPI().copyIn(
                    "COPY copy_manager_in_reader FROM STDIN", new StringReader(thousandRows()));
            assertEquals(1000L, copied);
            // pgjdbc 42.7.13: all 1000 rows are stored (P:6).
            assertEquals("1000", queryString(connection,
                    "SELECT count(*) FROM copy_manager_in_reader"));
            List<List<String>> result = rows(connection,
                    "SELECT a, b FROM copy_manager_in_reader ORDER BY a");
            // pgjdbc 42.7.13: the first and last rows (P:7-8).
            assertEquals(List.of("1", "row1"), result.get(0));
            assertEquals(List.of("1000", "row1000"), result.get(999));
        }
    }

    @Test
    void copyInStream(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_manager_in_stream (a int, b text)");
            byte[] data = thousandRows().getBytes(StandardCharsets.UTF_8);
            // pgjdbc 42.7.13: a 7-byte buffer still copies all 1000 rows (P:10-12).
            long copied = connection.getCopyAPI().copyIn(
                    "COPY copy_manager_in_stream FROM STDIN",
                    new ByteArrayInputStream(data), 7);
            assertEquals(1000L, copied);
            assertEquals("1000", queryString(connection,
                    "SELECT count(*) FROM copy_manager_in_stream"));
            assertEquals("500500", queryString(connection,
                    "SELECT sum(a) FROM copy_manager_in_stream"));
        }
    }

    @Test
    void copyInReaderMultibyte(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_manager_multibyte (b text)");
            String text = "gr\u00fc\u00dfe \u65e5\u672c\u8a9e";
            // pgjdbc 42.7.13: characters are UTF-8 encoded per 3-character chunk (P:13-14).
            long copied = connection.getCopyAPI().copyIn(
                    "COPY copy_manager_multibyte FROM STDIN",
                    new StringReader(text + '\n'), 3);
            assertEquals(1L, copied);
            // pgjdbc 42.7.13: the stored text matches the input (P:15).
            assertEquals(text, queryString(connection,
                    "SELECT b FROM copy_manager_multibyte"));
        }
    }

    @Test
    void copyOutWriter(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_manager_out (a int, b text)");
            update(connection, "INSERT INTO copy_manager_out VALUES (1, 'one'), (2, 'two'), "
                    + "(3, 'three'), (4, 'four'), (5, 'gr\u00fc\u00dfe')");
            TrackingWriter writer = new TrackingWriter();
            String copy = "COPY (SELECT a, b FROM copy_manager_out ORDER BY a) TO STDOUT";
            // pgjdbc 42.7.13: copyOut returns the command tag's row count (P:17).
            long copied = connection.getCopyAPI().copyOut(copy, writer);
            assertEquals(5L, copied);
            // pgjdbc 42.7.13: the exact text, UTF-8 decoded (P:18).
            assertEquals("1\tone\n2\ttwo\n3\tthree\n4\tfour\n5\tgr\u00fc\u00dfe\n",
                    writer.toString());
            // pgjdbc Javadoc: the caller's destination is not closed.
            assertFalse(writer.closed);
        }
    }

    @Test
    void copyOutStream(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_manager_out_stream (a int, b text)");
            update(connection, "INSERT INTO copy_manager_out_stream VALUES "
                    + "(1, 'one'), (2, 'two'), (3, 'three'), (4, 'four'), (5, 'gr\u00fc\u00dfe')");
            TrackingOutputStream stream = new TrackingOutputStream();
            String copy =
                    "COPY (SELECT a, b FROM copy_manager_out_stream ORDER BY a) TO STDOUT";
            // pgjdbc 42.7.13: copyOut returns the command tag's row count (P:20).
            long copied = connection.getCopyAPI().copyOut(copy, stream);
            assertEquals(5L, copied);
            // pgjdbc 42.7.13: the same text as UTF-8 bytes (P:21).
            assertArrayEquals(
                    "1\tone\n2\ttwo\n3\tthree\n4\tfour\n5\tgr\u00fc\u00dfe\n"
                            .getBytes(StandardCharsets.UTF_8),
                    stream.toByteArray());
            // pgjdbc Javadoc: the caller's destination is not closed.
            assertFalse(stream.closed);
        }
    }

    @Test
    void wrongDirection(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_manager_wrong_in (a int, b text)");
            update(connection, "INSERT INTO copy_manager_wrong_in VALUES (1, 'one')");
            CopyManager manager = connection.getCopyAPI();
            // pgjdbc 42.7.13: copyIn on COPY ... TO STDOUT is 42809 (P:22).
            assertSqlState(PSQLException.class, "42809",
                    () -> manager.copyIn("COPY copy_manager_wrong_in TO STDOUT"));
            // This driver's cancelCopy drains, so SELECT 1 works immediately;
            // pgjdbc leaves one result and fails the next statement 02000 (P:23-24).
            assertEquals("1", queryString(connection, "SELECT 1"));
            // pgjdbc 42.7.13: the refused copyIn leaves the table unchanged (P:25).
            assertEquals("1", queryString(connection,
                    "SELECT count(*) FROM copy_manager_wrong_in"));

            update(connection, "CREATE TABLE copy_manager_wrong_out (a int, b text)");
            // pgjdbc 42.7.13: copyOut on COPY ... FROM STDIN is 42809 (P:26).
            assertSqlState(PSQLException.class, "42809",
                    () -> manager.copyOut("COPY copy_manager_wrong_out FROM STDIN"));
            // pgjdbc 42.7.13: the connection is usable immediately (P:27-28).
            assertEquals("1", queryString(connection, "SELECT 1"));
            // pgjdbc 42.7.13: the refused copyOut leaves the table empty (P:29).
            assertEquals("0", queryString(connection,
                    "SELECT count(*) FROM copy_manager_wrong_out"));
        }
    }

    @Test
    void readerFails(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_manager_reader_fails (a int, b text)");
            IOException failure = new IOException("reader failed");
            Reader reader = new Reader() {
                private final StringReader delegate = new StringReader("1\tone\n2\ttwo\n");

                @Override
                public int read(char[] chars, int offset, int length) throws IOException {
                    int read = delegate.read(chars, offset, length);
                    if (read < 0) {
                        throw failure;
                    }
                    return read;
                }

                @Override
                public void close() {
                }
            };
            CopyManager manager = connection.getCopyAPI();
            // pgjdbc 42.7.13: the caller's IOException surfaces unchanged (P:30-31).
            IOException thrown = assertThrows(IOException.class,
                    () -> manager.copyIn("COPY copy_manager_reader_fails FROM STDIN", reader));
            assertSame(failure, thrown);
            assertNull(thrown.getCause());
            // COPY is atomic: the rows written before the failure are not stored (P:34).
            assertEquals("0", queryString(connection,
                    "SELECT count(*) FROM copy_manager_reader_fails"));
            // This driver's cancelCopy drains; pgjdbc fails no immediate SELECT (P:32-33).
            assertEquals("1", queryString(connection, "SELECT 1"));
        }
    }

    @Test
    void writerFails(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_manager_writer_fails (a int, b text)");
            update(connection, "INSERT INTO copy_manager_writer_fails VALUES "
                    + "(1, 'one'), (2, 'two')");
            IOException failure = new IOException("writer failed");
            FailingWriter writer = new FailingWriter(failure);
            String copy =
                    "COPY (SELECT a, b FROM copy_manager_writer_fails ORDER BY a) TO STDOUT";
            CopyManager manager = connection.getCopyAPI();
            // pgjdbc 42.7.13: the caller's IOException surfaces unchanged (P:35).
            IOException thrown =
                    assertThrows(IOException.class, () -> manager.copyOut(copy, writer));
            assertSame(failure, thrown);
            assertNull(thrown.getCause());
            // The copy is cancelled; the data is unchanged (P:38).
            assertEquals("2", queryString(connection,
                    "SELECT count(*) FROM copy_manager_writer_fails"));
            // This driver's cancelCopy drains, so SELECT 1 works immediately;
            // pgjdbc leaves one result and fails the next statement 02000 (P:36-37).
            assertEquals("1", queryString(connection, "SELECT 1"));
        }
    }

    @Test
    void byteStreamWriter(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_manager_stream (a int, b text)");
            ByteBufferByteStreamWriter writer = new ByteBufferByteStreamWriter(
                    ByteBuffer.wrap("1\tone\n2\ttwo\n".getBytes(StandardCharsets.UTF_8)));
            // pgjdbc 42.7.13: the length is memoized at construction (P:41).
            assertEquals(12, writer.getLength());
            long copied = connection.getCopyAPI().copyIn(
                    "COPY copy_manager_stream FROM STDIN", writer);
            assertEquals(2L, copied);
            // pgjdbc 42.7.13: the length does not change after the copy (P:41).
            assertEquals(12, writer.getLength());
            // pgjdbc 42.7.13: both rows are stored (P:42-43).
            assertEquals("2", queryString(connection,
                    "SELECT count(*) FROM copy_manager_stream"));
            assertEquals(List.of(List.of("1", "one"), List.of("2", "two")),
                    rows(connection, "SELECT a, b FROM copy_manager_stream ORDER BY a"));
        }
    }

    @Test
    void byteBufferUnit() throws IOException {
        // pgjdbc 42.7.13: a sliced heap buffer writes only its remaining bytes (P:47-48).
        ByteBuffer heap = ByteBuffer.wrap("abcdef".getBytes(StandardCharsets.US_ASCII));
        heap.position(1);
        heap.limit(4);
        ByteBufferByteStreamWriter heapWriter = new ByteBufferByteStreamWriter(heap);
        assertEquals(3, heapWriter.getLength());
        TrackingOutputStream heapTarget = new TrackingOutputStream();
        heapWriter.writeTo(() -> heapTarget);
        assertArrayEquals("bcd".getBytes(StandardCharsets.US_ASCII), heapTarget.toByteArray());
        assertFalse(heapTarget.closed);

        // pgjdbc 42.7.13: a direct buffer writes its remaining bytes (P:49-50).
        ByteBuffer direct = ByteBuffer.allocateDirect(6);
        direct.put("abcdef".getBytes(StandardCharsets.US_ASCII));
        direct.flip();
        direct.position(2);
        ByteBufferByteStreamWriter directWriter = new ByteBufferByteStreamWriter(direct);
        assertEquals(4, directWriter.getLength());
        TrackingOutputStream directTarget = new TrackingOutputStream();
        directWriter.writeTo(() -> directTarget);
        assertArrayEquals("cdef".getBytes(StandardCharsets.US_ASCII), directTarget.toByteArray());
        assertFalse(directTarget.closed);
    }

    @Test
    void emptyInput(TestDatabase db) throws SQLException, IOException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_manager_empty (a int, b text)");
            // pgjdbc 42.7.13: an empty reader copies zero rows (P:45-46).
            long copied = connection.getCopyAPI().copyIn(
                    "COPY copy_manager_empty FROM STDIN", new StringReader(""));
            assertEquals(0L, copied);
            assertEquals("0", queryString(connection,
                    "SELECT count(*) FROM copy_manager_empty"));
        }
    }

    private static String thousandRows() {
        StringBuilder rows = new StringBuilder();
        for (int i = 1; i <= 1000; i++) {
            rows.append(i).append('\t').append("row").append(i).append('\n');
        }
        return rows.toString();
    }

    private static final class TrackingWriter extends StringWriter {
        private boolean closed;

        @Override
        public void close() {
            closed = true;
        }
    }

    private static final class TrackingOutputStream extends ByteArrayOutputStream {
        private boolean closed;

        @Override
        public void close() {
            closed = true;
        }
    }

    private static final class FailingWriter extends Writer {
        private final IOException failure;

        FailingWriter(IOException failure) {
            this.failure = failure;
        }

        @Override
        public void write(char[] chars, int offset, int length) throws IOException {
            throw failure;
        }

        @Override
        public void flush() {
        }

        @Override
        public void close() {
        }
    }
}