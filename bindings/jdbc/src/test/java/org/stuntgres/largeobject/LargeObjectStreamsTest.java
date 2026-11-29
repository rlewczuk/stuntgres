package org.stuntgres.largeobject;

import static java.nio.charset.StandardCharsets.US_ASCII;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.sql.SQLException;
import java.util.Arrays;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

// pgjdbc 42.7.13 against PostgreSQL 18.6, .cswd/tmp/JDBC-LOB-02-STREAMS/probe.out
// (LobStreamsProbe.java, never committed): one line below names the probe section
// behind each test method; literals marked there are the recorded values.
// readAll: probes 1-6.
// limit: probes 7-18 and 46.
// markReset: probes 19-23.
// skip: probes 24-27.
// readAfterClose: probes 28-31.
// writeBuffered: probes 32-35 and 44-45.
// closeFlushes: probes 36-37.
// writeAfterClose: probes 38-40.
// bufferSizes: probes 41-43.
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class LargeObjectStreamsTest {
    @Test
    void readAll(TestDatabase db) throws IOException, SQLException {
        byte[] payload = patterned(600000, 'a', 26);
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long oid = create(connection, manager, payload);
            LargeObject lo = manager.open(oid);
            lo.seek(0);
            InputStream in = lo.getInputStream();
            byte[] out = new byte[600000];
            int total = readFully(in, out);
            assertEquals(600000, total);                        // probe 2
            assertEquals(97, out[0] & 0xFF);                    // probe 2
            assertEquals(120, out[599999] & 0xFF);              // probe 2
            assertArrayEquals(payload, out);                    // echo of the payload
            assertEquals(-1, in.read());                        // probe 3
            assertEquals(600000L, lo.tell64());                 // probe 4
            in.close();
            assertSqlState("55000", () -> lo.read(1));          // probe 5
            LargeObject again = manager.open(oid); again.seek(0);
            InputStream bytes = again.getInputStream();
            int ones = 0;
            while (bytes.read() >= 0) {
                ones++;
            }
            assertEquals(600000, ones);                         // probe 6
            assertEquals(-1, bytes.read());                     // probe 6
            bytes.close();
            remove(connection, manager, oid);
        }
    }

    @Test
    void limit(TestDatabase db) throws IOException, SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long oid = create(connection, manager, "0123456789abcdef".getBytes(US_ASCII));
            LargeObject lo = manager.open(oid);
            lo.seek(0);
            InputStream in = lo.getInputStream(5L);
            assertEquals(0L, lo.tell64());                      // probe 7
            assertEquals(48, in.read());                        // probe 8
            assertEquals(49, in.read());                        // probe 9
            assertEquals(50, in.read());                        // probe 10
            assertEquals(51, in.read());                        // probe 11
            assertEquals(52, in.read());                        // probe 12
            assertEquals(-1, in.read());                        // probe 13
            assertEquals(-1, in.read(new byte[10]));            // probe 14
            in.close();
            // probe 15's tell after the read (16) is a prefetch difference: not asserted.
            LargeObject moved = manager.open(oid);
            moved.seek(2);
            InputStream relative = moved.getInputStream(5L);
            byte[] five = new byte[5];
            assertEquals(5, readFully(relative, five));
            assertArrayEquals("23456".getBytes(US_ASCII), five); // probe 16
            assertEquals(-1, relative.read());                   // probe 16
            moved.close();
            LargeObject skipped = manager.open(oid);
            skipped.seek(0);
            InputStream skipIn = skipped.getInputStream(5L);
            assertEquals(5L, skipIn.skip(20));                   // probe 17
            assertEquals(5L, skipped.tell64());                  // probe 17
            assertEquals(-1, skipIn.read());                     // probe 17
            skipIn.close();
            LargeObject zero = manager.open(oid);
            zero.seek(0);
            InputStream noBytes = zero.getInputStream(0L);
            assertEquals(-1, noBytes.read());                    // probe 18
            assertEquals(-1, noBytes.read(new byte[10]));        // probe 18
            assertEquals(0, noBytes.read(new byte[10], 0, 0));   // probe 18
            assertEquals(0L, zero.tell64());                     // probe 18
            noBytes.close();
            LargeObject atEnd = manager.open(oid);
            atEnd.seek(0);
            atEnd.read(16);
            InputStream tail = atEnd.getInputStream();
            assertEquals(-1, tail.read());                       // probe 46
            assertEquals(0, tail.read(new byte[10], 0, 0));      // probe 46
            tail.close();
            atEnd.close();
            remove(connection, manager, oid);
        }
    }

    @Test
    void markReset(TestDatabase db) throws IOException, SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long oid = create(connection, manager, patterned(600000, '0', 10));
            LargeObject lo = manager.open(oid);
            lo.seek(0);
            InputStream in = lo.getInputStream();
            assertEquals(48, in.read()); assertEquals(49, in.read()); // probe 19
            in.mark(0);
            byte[] three = new byte[3];
            assertEquals(3, in.read(three, 0, 3));              // probe 20
            assertArrayEquals("234".getBytes(US_ASCII), three); // probe 20
            in.reset();
            byte[] again = new byte[3];
            assertEquals(3, in.read(again, 0, 3));              // probe 21
            assertArrayEquals("234".getBytes(US_ASCII), again); // probe 21
            in.mark(1);
            byte[] sink = new byte[600000];
            int deep = 0;
            int count;
            while ((count = in.read(sink, 0, sink.length)) > 0) {
                deep += count;
            }
            assertEquals(599995, deep);                         // probe 22
            assertEquals(-1, in.read());                        // probe 22
            in.reset();
            byte[] deepAgain = new byte[3];
            in.read(deepAgain, 0, 3);
            assertArrayEquals("567".getBytes(US_ASCII), deepAgain); // probe 23
            in.close();
            remove(connection, manager, oid);
        }
    }

    @Test
    void skip(TestDatabase db) throws IOException, SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long oid = create(connection, manager, "0123456789".getBytes(US_ASCII));
            LargeObject lo = manager.open(oid);
            lo.seek(0);
            InputStream in = lo.getInputStream();
            assertEquals(4L, in.skip(4));                        // probe 24
            assertEquals(4L, lo.tell64());                       // probe 24
            assertEquals(52, in.read());                         // probe 24
            assertEquals(0L, in.skip(0)); assertEquals(0L, in.skip(-3)); // probe 25
            // probe 25's tell (10) is a prefetch result: not asserted.
            in.close();
            LargeObject past = manager.open(oid);
            past.seek(0);
            InputStream pastIn = past.getInputStream();
            assertEquals(100L, pastIn.skip(100));                // probe 26
            assertEquals(100L, past.tell64());                   // probe 26
            assertEquals(-1, pastIn.read());                     // probe 26
            pastIn.close();
            LargeObject bounded = manager.open(oid);
            bounded.seek(0);
            InputStream boundedIn = bounded.getInputStream(3L);
            assertEquals(3L, boundedIn.skip(10));                // probe 27
            assertEquals(3L, bounded.tell64());                  // probe 27
            assertEquals(-1, boundedIn.read());                  // probe 27
            boundedIn.close();
            remove(connection, manager, oid);
        }
    }

    @Test
    void readAfterClose(TestDatabase db) throws IOException, SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long oid = create(connection, manager, "0123456789".getBytes(US_ASCII));
            LargeObject lo = manager.open(oid);
            lo.seek(0);
            InputStream in = lo.getInputStream();
            in.close();
            IOException read = assertThrows(IOException.class, in::read);       // probe 28
            assertNull(read.getCause());                                        // probe 28
            IOException readBytes = assertThrows(IOException.class,
                    () -> in.read(new byte[1], 0, 1));                          // probe 29
            assertNull(readBytes.getCause());                                   // probe 29
            assertEquals(0, in.read(new byte[4], 0, 0));                        // probe 30
            assertSqlState("55000", () -> lo.read(1));                          // probe 31
            remove(connection, manager, oid);
        }
    }

    @Test
    void writeBuffered(TestDatabase db) throws IOException, SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long first = create(connection, manager, new byte[0]);
            long second = create(connection, manager, new byte[0]);
            LargeObject writer = manager.open(first, LargeObjectManager.READWRITE);
            LargeObject reader = manager.open(first, LargeObjectManager.READWRITE);
            OutputStream out = writer.getOutputStream();
            out.write("abcd".getBytes(US_ASCII));
            assertEquals(0, reader.read(10).length);            // probe 32
            assertEquals(0L, writer.tell64());                  // probe 32
            out.flush();
            reader.seek(0);
            byte[] data = reader.read(10);
            assertArrayEquals("abcd".getBytes(US_ASCII), data); // probe 33
            assertEquals(4, data.length);                       // probe 33
            assertEquals(4L, writer.tell64());                  // probe 33
            reader.close();
            LargeObject writer2 = manager.open(second, LargeObjectManager.READWRITE);
            LargeObject reader2 = manager.open(second, LargeObjectManager.READWRITE);
            OutputStream out2 = writer2.getOutputStream();
            out2.write('x'); out2.write('y'); out2.write('z');
            assertEquals(0, reader2.read(10).length);           // probe 34
            assertEquals(0L, writer2.tell64());                 // probe 34
            out2.flush();
            reader2.seek(0);
            byte[] xyz = reader2.read(10);
            assertArrayEquals("xyz".getBytes(US_ASCII), xyz);   // probe 35
            assertEquals(3L, writer2.tell64());                 // probe 35
            out2.close();
            reader2.close();
            // probe 44-45: the handle closes underneath the stream, so the flush fails.
            writer.close();
            out.write(65);                                      // probe 44
            IOException failure = assertThrows(IOException.class, out::flush); // probe 45
            assertNotNull(failure.getCause());                  // probe 45
            assertTrue(failure.getCause() instanceof SQLException);
            assertEquals("55000", ((SQLException) failure.getCause()).getSQLState());
            out.close();                                        // no database call
            remove(connection, manager, first, second);
        }
    }

    @Test
    void closeFlushes(TestDatabase db) throws IOException, SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long oid = create(connection, manager, new byte[0]);
            LargeObject writer = manager.open(oid, LargeObjectManager.READWRITE);
            OutputStream out = writer.getOutputStream();
            out.write("01234".getBytes(US_ASCII));
            out.close();
            LargeObject reader = manager.open(oid);
            byte[] data = reader.read(10);
            assertArrayEquals("01234".getBytes(US_ASCII), data); // probe 36
            assertEquals(5, data.length);                       // probe 36
            IOException later = assertThrows(IOException.class, () -> out.write('A')); // probe 37
            assertNull(later.getCause());                       // probe 37
            assertSqlState("55000", () -> writer.tell64());     // the stream closed the handle
            reader.close();
            remove(connection, manager, oid);
        }
    }

    @Test
    void writeAfterClose(TestDatabase db) throws IOException, SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long oid = create(connection, manager, new byte[0]);
            LargeObject writer = manager.open(oid, LargeObjectManager.READWRITE);
            OutputStream out = writer.getOutputStream();
            out.close();
            IOException one = assertThrows(IOException.class, () -> out.write(65)); // probe 38
            assertNull(one.getCause());                                         // probe 38
            IOException many = assertThrows(IOException.class,
                    () -> out.write(new byte[] {1, 2}));                        // probe 39
            assertNull(many.getCause());                                        // probe 39
            IOException flushed = assertThrows(IOException.class, out::flush);  // probe 40
            assertNull(flushed.getCause());                                     // probe 40
            assertDoesNotThrow(out::close);                  // idempotent close
            remove(connection, manager, oid);
        }
    }

    @Test
    void bufferSizes(TestDatabase db) throws IOException, SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            LargeObjectManager manager = connection.getLargeObjectAPI();
            long oid = create(connection, manager, "0123456789a".getBytes(US_ASCII));
            LargeObject lo = manager.open(oid);
            lo.seek(0);
            InputStream tiny = lo.getInputStream(1, Long.MAX_VALUE);
            byte[] first = new byte[11];
            assertEquals(11, readFully(tiny, first));            // probe 41
            assertArrayEquals("0123456789a".getBytes(US_ASCII), first); // probe 41
            assertEquals(-1, tiny.read());                       // probe 41
            tiny.close();
            LargeObject big = manager.open(oid);
            big.seek(0);
            InputStream huge = big.getInputStream(1048576, 11);
            byte[] second = new byte[11];
            assertEquals(11, readFully(huge, second));           // probe 42
            assertArrayEquals("0123456789a".getBytes(US_ASCII), second); // probe 42
            assertEquals(-1, huge.read());                       // probe 42
            huge.close();
            LargeObject combo = manager.open(oid);
            combo.seek(0);
            InputStream tinyLimit = combo.getInputStream(1, 5L);
            byte[] third = new byte[11];
            assertEquals(5, readFully(tinyLimit, third));        // probe 43
            assertArrayEquals("01234".getBytes(US_ASCII), Arrays.copyOf(third, 5)); // probe 43
            assertArrayEquals(new byte[6], Arrays.copyOfRange(third, 5, 11));      // probe 43
            assertEquals(-1, tinyLimit.read());                  // probe 43
            tinyLimit.close();
            remove(connection, manager, oid);
        }
    }

    private static byte[] patterned(int length, char base, int modulus) {
        byte[] payload = new byte[length];
        for (int i = 0; i < length; i++) {
            payload[i] = (byte) (base + i % modulus);
        }
        return payload;
    }

    private static long create(BaseConnection connection, LargeObjectManager manager,
            byte[] payload) throws SQLException {
        long oid = manager.createLO();
        LargeObject object = manager.open(oid, LargeObjectManager.READWRITE);
        if (payload.length > 0) {
            object.write(payload);
        }
        object.close();
        connection.commit();
        return oid;
    }

    private static void remove(BaseConnection connection, LargeObjectManager manager, long... oids)
            throws SQLException {
        for (long oid : oids) {
            manager.delete(oid);
        }
        connection.commit();
    }

    private static int readFully(InputStream in, byte[] dest) throws IOException {
        int total = 0;
        while (total < dest.length) {
            int count = in.read(dest, total, dest.length - total);
            if (count < 0) {
                break;
            }
            total += count;
        }
        return total;
    }
}
