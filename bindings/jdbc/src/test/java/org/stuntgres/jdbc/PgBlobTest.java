package org.stuntgres.jdbc;

import static java.nio.charset.StandardCharsets.US_ASCII;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.stuntgres.largeobject.LargeObject;
import org.stuntgres.largeobject.LargeObjectManager;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

// pgjdbc 42.7.13 against PostgreSQL 18.6, .cswd/tmp/JDBC-LOB-03A-BLOB/probe.out
// (PgBlobProbe.java, never committed): the comment on each case names the probe lines
// behind its literals. The relative position and no-backtracking results are pgjdbc's.
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class PgBlobTest {
    private static final byte[] TEN = "0123456789".getBytes(US_ASCII);

    @Test
    void lengthAndBytes(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection, "0123456789");
            PgBlob blob = new PgBlob(connection, oid);
            assertEquals(oid, blob.oid());                                     // required helper
            assertEquals(10L, blob.length());                                  // probe 3
            assertArrayEquals("0123".getBytes(US_ASCII), blob.getBytes(1, 4)); // probe 4
            assertArrayEquals("789".getBytes(US_ASCII), blob.getBytes(8, 10)); // probe 5
            assertArrayEquals("9".getBytes(US_ASCII), blob.getBytes(10, 1));   // probe 6
            assertArrayEquals(new byte[0], blob.getBytes(11, 1));              // probe 7
            assertArrayEquals(new byte[0], blob.getBytes(1, 0));               // probe 8
            assertArrayEquals(TEN, blob.getBytes(1, 20));                      // probe 9
        }
    }

    @Test
    void badPosition(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            PgBlob blob = new PgBlob(connection, create(connection, "0123456789"));
            assertSqlState(PSQLException.class, "22023", () -> blob.getBytes(0, 1));  // probe 11
            assertSqlState(PSQLException.class, "22023", () -> blob.getBytes(-1, 1)); // probe 12
            assertSqlState(PSQLException.class, "22023",
                    () -> blob.position("0".getBytes(US_ASCII), 0));                 // probe 13
            assertSqlState(PSQLException.class, "22023",
                    () -> blob.setBytes(0, "x".getBytes(US_ASCII)));                 // probe 14
            assertSqlState(PSQLException.class, "22023",
                    () -> blob.setBinaryStream(0));                                  // probe 15
            // design 5.4 (pgjdbc assertPosition): above the 2^31-1 index; not probed
            assertSqlState(PSQLException.class, "22023",
                    () -> blob.getBytes(2147483649L, 1));
            assertEquals(10L, blob.length());   // the client checks did not abort the transaction
        }
    }

    @Test
    void position(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            PgBlob blob = new PgBlob(connection, create(connection, "0123456789"));
            PgBlob pattern = new PgBlob(connection, create(connection, "89"));
            PgBlob aaa = new PgBlob(connection, create(connection, "aaa"));
            PgBlob aab = new PgBlob(connection, create(connection, "aab"));
            assertEquals(4L, blob.position("345".getBytes(US_ASCII), 1));            // probe 17
            assertEquals(1L, blob.position("345".getBytes(US_ASCII), 4));            // probe 18
            assertEquals(-1L, blob.position("345".getBytes(US_ASCII), 5));           // probe 19
            assertEquals(1L, blob.position("0123456789".getBytes(US_ASCII), 1));     // probe 20
            assertEquals(-1L, blob.position("xyz".getBytes(US_ASCII), 1));           // probe 21
            // pgjdbc's results are relative to start and do not backtrack: a match at
            // absolute 9 with start 3 returns 7, and "ab" in "aab" returns -1.
            assertEquals(7L, blob.position(pattern, 3));                             // probe 22
            assertEquals(-1L, blob.position(pattern, 10));                           // probe 23
            assertEquals(9L, blob.position(pattern, 1));                             // probe 24
            assertEquals(1L, aaa.position("aa".getBytes(US_ASCII), 1));              // probe 25
            assertEquals(-1L, aab.position("ab".getBytes(US_ASCII), 1));             // probe 26
        }
    }

    @Test
    void setBytes(TestDatabase db) throws IOException, SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            PgBlob blob = new PgBlob(connection, create(connection, "0123456789"));
            assertEquals(10L, blob.length());                                   // probe 68
            assertEquals(1, blob.setBytes(2, "A".getBytes(US_ASCII)));          // probe 69
            assertArrayEquals("0A23456789".getBytes(US_ASCII),
                    blob.getBytes(1, 20));                                      // probe 70
            try (InputStream in = blob.getBinaryStream()) {
                assertArrayEquals("0A23456789".getBytes(US_ASCII),
                        in.readAllBytes());                                     // probe 71
            }
            assertEquals(1, blob.setBytes(4, "B".getBytes(US_ASCII)));          // probe 72
            assertArrayEquals("0A2B456789".getBytes(US_ASCII),
                    blob.getBytes(1, 20));                                      // probe 73

            PgBlob other = new PgBlob(connection, create(connection, "0123456789"));
            assertEquals(2, other.setBytes(3, "ab".getBytes(US_ASCII)));        // probe 28
            assertEquals(10L, other.length());                                  // probe 29
            assertArrayEquals("01ab456789".getBytes(US_ASCII),
                    other.getBytes(1, 20));                                     // probe 30
            assertEquals(2, other.setBytes(12, "XY".getBytes(US_ASCII)));       // probe 31
            assertEquals(13L, other.length());                                  // probe 32
            assertArrayEquals(new byte[] {'0', '1', 'a', 'b', '4', '5', '6', '7', '8', '9', 0,
                    'X', 'Y'}, other.getBytes(1, 20));                          // probe 33
            assertThrows(NullPointerException.class,
                    () -> other.setBytes(1, null));                             // probe 34

            PgBlob third = new PgBlob(connection, create(connection, "0123456789"));
            assertEquals(1, third.setBytes(5, "XYZ".getBytes(US_ASCII), 1, 1)); // probe 36
            assertArrayEquals("0123Y56789".getBytes(US_ASCII),
                    third.getBytes(1, 20));                                     // probe 37
            assertEquals(0, third.setBytes(1, "XYZ".getBytes(US_ASCII), 1, 0)); // probe 38
            assertArrayEquals("0123Y56789".getBytes(US_ASCII),
                    third.getBytes(1, 20));                                     // probe 39
        }
    }

    @Test
    void setBinaryStream(TestDatabase db) throws IOException, SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            PgBlob blob = new PgBlob(connection, create(connection, "0123456789"));
            try (OutputStream out = blob.setBinaryStream(5)) {
                out.write("ZZ".getBytes(US_ASCII));
            }
            assertEquals(10L, blob.length());                                   // probe 41
            assertArrayEquals("0123ZZ6789".getBytes(US_ASCII),
                    blob.getBytes(1, 20));                                      // probe 42
            try (OutputStream out = blob.setBinaryStream(11)) {
                out.write("Q".getBytes(US_ASCII));
            }
            assertEquals(11L, blob.length());                                   // probe 43
            assertArrayEquals("0123ZZ6789Q".getBytes(US_ASCII),
                    blob.getBytes(1, 20));                                      // probe 44
        }
    }

    @Test
    void truncate(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            PgBlob blob = new PgBlob(connection, create(connection, "0123456789"));
            blob.truncate(4);
            assertEquals(4L, blob.length());                                    // probe 46
            assertArrayEquals("0123".getBytes(US_ASCII), blob.getBytes(1, 20)); // probe 47

            PgBlob empty = new PgBlob(connection, create(connection, "0123456789"));
            empty.truncate(0);
            assertEquals(0L, empty.length());                                   // probe 48
            assertArrayEquals(new byte[0], empty.getBytes(1, 20));              // probe 49

            PgBlob negative = new PgBlob(connection, create(connection, "0123456789"));
            assertSqlState(PSQLException.class, "22023",
                    () -> negative.truncate(-1));                                       // probe 51
            // the negative check is client-side and does not abort the transaction
            assertEquals(10L, negative.length());

            PgBlob extended = new PgBlob(connection, create(connection, "0123456789"));
            extended.truncate(12);
            assertEquals(12L, extended.length());                               // probe 53
            assertArrayEquals(new byte[] {'0', '1', '2', '3', '4', '5', '6', '7', '8', '9', 0, 0},
                    extended.getBytes(1, 20));                                  // probe 54
        }
    }

    @Test
    void subStream(TestDatabase db) throws IOException, SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            PgBlob blob = new PgBlob(connection, create(connection, "0123456789"));
            try (InputStream in = blob.getBinaryStream(2, 3)) {
                assertArrayEquals("123".getBytes(US_ASCII), in.readAllBytes()); // probe 56
            }
            try (InputStream in = blob.getBinaryStream(1, 0)) {
                assertArrayEquals(new byte[0], in.readAllBytes());              // probe 57, 61
            }
            try (InputStream in = blob.getBinaryStream(8, 10)) {
                assertArrayEquals("789".getBytes(US_ASCII), in.readAllBytes()); // probe 58
            }
            assertEquals(10L, blob.length());                                   // probe 59
            try (InputStream in = blob.getBinaryStream(11, 1)) {
                assertArrayEquals(new byte[0], in.readAllBytes());              // probe 62, 64
            }
            // probe 66: pos 0 is not a client check; the copy's seek reaches the server,
            // raises 22023 ("invalid large object seek target: -1") and aborts the transaction.
            assertSqlState(PSQLException.class, "22023",
                    () -> blob.getBinaryStream(0, 1));
            connection.rollback();   // the aborted transaction; the object was never committed
        }
    }

    @Test
    void free(TestDatabase db) throws IOException, SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            PgBlob blob = new PgBlob(connection, create(connection, "0123456789"));
            PgBlob pattern = new PgBlob(connection, create(connection, "2"));
            assertEquals(10L, blob.length());                                   // opens READ
            InputStream whole = blob.getBinaryStream();
            assertEquals(10, whole.readAllBytes().length);                      // probe 3 value
            InputStream part = blob.getBinaryStream(2, 3);
            assertEquals(3, part.readAllBytes().length);                        // probe 56 value
            OutputStream writer = blob.setBinaryStream(1);                      // opens READWRITE
            blob.free();
            assertDoesNotThrow(blob::free);                                     // probe 75, 86
            assertSqlState(PSQLException.class, "55000", () -> blob.length());   // probe 76
            assertSqlState(PSQLException.class, "55000", () -> blob.getBytes(1, 1)); // probe 77
            assertSqlState(PSQLException.class, "55000",
                    () -> blob.getBinaryStream());                              // probe 78
            assertSqlState(PSQLException.class, "55000",
                    () -> blob.getBinaryStream(2, 3));                          // probe 79
            assertSqlState(PSQLException.class, "55000",
                    () -> blob.position("2".getBytes(US_ASCII), 1));            // probe 80
            assertSqlState(PSQLException.class, "55000",
                    () -> blob.position(pattern, 1));                           // probe 81
            assertSqlState(PSQLException.class, "55000",
                    () -> blob.setBytes(1, "x".getBytes(US_ASCII)));            // probe 82
            assertSqlState(PSQLException.class, "55000",
                    () -> blob.setBinaryStream(1));                             // probe 83
            assertSqlState(PSQLException.class, "55000", () -> blob.truncate(1)); // probe 84
        }
    }

    @Test
    void autocommit(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection, "0123456789");
            connection.commit();
            connection.setAutoCommit(true);
            PgBlob blob = new PgBlob(connection, oid);
            assertNotNull(blob);                                                // probe 88
            assertSqlState(PSQLException.class, "25P01", () -> blob.length());  // probe 89
            assertSqlState(PSQLException.class, "25P01",
                    () -> blob.getBytes(1, 1));                                 // probe 90
            assertSqlState(PSQLException.class, "25P01",
                    () -> blob.getBinaryStream());                              // probe 91
            assertSqlState(PSQLException.class, "25P01",
                    () -> blob.getBinaryStream(2, 3));                          // probe 92
            assertSqlState(PSQLException.class, "25P01",
                    () -> blob.position("0".getBytes(US_ASCII), 1));            // probe 93
            assertSqlState(PSQLException.class, "25P01",
                    () -> blob.setBytes(1, "x".getBytes(US_ASCII)));            // probe 94
            assertSqlState(PSQLException.class, "25P01",
                    () -> blob.setBinaryStream(1));                             // probe 95
            assertSqlState(PSQLException.class, "25P01", () -> blob.truncate(1)); // probe 96
            assertDoesNotThrow(blob::free);                                     // probe 97
            connection.setAutoCommit(false);
            connection.getLargeObjectAPI().delete(oid);
            connection.commit();
        }
    }

    private static long create(PgConnection connection, String payload) throws SQLException {
        LargeObjectManager manager = connection.getLargeObjectAPI();
        long oid = manager.createLO();
        try (LargeObject object = manager.open(oid, LargeObjectManager.READWRITE)) {
            object.write(payload.getBytes(US_ASCII));
        }
        return oid;
    }
}