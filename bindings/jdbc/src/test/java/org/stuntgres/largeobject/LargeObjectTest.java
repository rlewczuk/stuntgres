package org.stuntgres.largeobject;

import static java.nio.charset.StandardCharsets.US_ASCII;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.io.OutputStream;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.Arrays;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.JdbcAsserts;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.ByteStreamTarget;
import org.stuntgres.util.ByteStreamWriter;

// pgjdbc 42.7.13 against PostgreSQL 18.6, probe.out sections for the ten cases:
// .cswd/tmp/JDBC-LOB-01A-OBJECT/probe.out (one section per test method below).
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class LargeObjectTest {
    private static final int READ = 0x00040000;   // LargeObjectManager.READ in LOB-01B
    private static final int WRITE = 0x00020000;  // LargeObjectManager.WRITE in LOB-01B
    private static final int READWRITE = READ | WRITE;

    @Test
    void writeReadBack(TestDatabase db) throws SQLException {
        byte[] data = "0123456789".getBytes(US_ASCII);
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection);
            LargeObject object = new LargeObject(connection, oid, READWRITE, false);
            object.write(data);
            assertEquals(10L, object.tell64());
            assertEquals(10, object.tell());
            assertEquals(10L, object.size64());
            assertEquals(10L, object.tell64());
            assertEquals(10, object.size());
            assertEquals(10L, object.tell64());
            object.seek(0, LargeObject.SEEK_SET);
            assertArrayEquals(data, object.read(10));
            assertEquals(10L, object.tell64());
            object.close();
            remove(connection, oid);
            connection.commit();
        }
    }

    @Test
    void readPastEnd(TestDatabase db) throws SQLException {
        byte[] data = "0123456789".getBytes(US_ASCII);
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection);
            LargeObject object = new LargeObject(connection, oid, READWRITE, false);
            object.write(data);
            object.seek(0, LargeObject.SEEK_SET);
            byte[] all = object.read(20);
            assertEquals(10, all.length);
            assertArrayEquals(data, all);
            object.seek(0);
            byte[] buf = new byte[32];
            assertEquals(10, object.read(buf, 0, 20));
            object.seek(0);
            object.read(10);
            assertEquals(0, object.read(5).length);
            assertEquals(0, object.read(buf, 0, 20));
            object.seek64(0, LargeObject.SEEK_END);
            assertEquals(0, object.read(1).length);
            object.close();
            remove(connection, oid);
            connection.commit();
        }
    }

    @Test
    void seekWhence(TestDatabase db) throws SQLException {
        byte[] data = "0123456789".getBytes(US_ASCII);
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection);
            LargeObject object = new LargeObject(connection, oid, READWRITE, false);
            object.write(data);
            object.seek(3, LargeObject.SEEK_SET);
            assertEquals(3L, object.tell64());
            object.seek(2, LargeObject.SEEK_CUR);
            assertEquals(5L, object.tell64());
            object.seek(-1, LargeObject.SEEK_END);
            assertEquals(9L, object.tell64());
            assertArrayEquals("9".getBytes(US_ASCII), object.read(1));
            object.seek(4);
            assertEquals(4L, object.tell64());
            assertEquals(4, object.tell());
            object.seek64(6, LargeObject.SEEK_SET);
            assertEquals(6L, object.tell64());
            object.close();
            remove(connection, oid);
            connection.commit();
        }
    }

    @Test
    void truncate(TestDatabase db) throws SQLException {
        byte[] data = "0123456789".getBytes(US_ASCII);
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection);
            LargeObject object = new LargeObject(connection, oid, READWRITE, false);
            object.write(data);
            object.seek(2, LargeObject.SEEK_SET);
            object.truncate64(4);
            assertEquals(4L, object.size64());
            assertEquals(2L, object.tell64());
            object.seek(0);
            assertArrayEquals("0123".getBytes(US_ASCII), object.read(10));
            object.truncate(7);
            object.seek(0);
            byte[] grown = object.read(10);
            assertEquals(7, grown.length);
            assertEquals(7L, object.size64());
            assertEquals(7, object.size());
            assertArrayEquals("0123".getBytes(US_ASCII), Arrays.copyOf(grown, 4));
            assertEquals(0, grown[4]);
            assertEquals(0, grown[5]);
            assertEquals(0, grown[6]);
            object.close();
            remove(connection, oid);
            connection.commit();
        }
    }

    @Test
    void copy(TestDatabase db) throws SQLException {
        byte[] data = "0123456789".getBytes(US_ASCII);
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection);
            LargeObject object = new LargeObject(connection, oid, READWRITE, false);
            object.write(data);
            object.seek(5, LargeObject.SEEK_SET);
            LargeObject copy = object.copy();
            assertEquals(5L, object.tell64());
            assertEquals(0L, copy.tell64());
            assertEquals(object.getLongOID(), copy.getLongOID());
            assertArrayEquals("01".getBytes(US_ASCII), copy.read(2));
            copy.seek(0, LargeObject.SEEK_SET);
            copy.write("ab".getBytes(US_ASCII));
            copy.close();
            object.seek(0, LargeObject.SEEK_SET);
            assertArrayEquals("ab23456789".getBytes(US_ASCII), object.read(10));
            assertEquals(10L, object.tell64());
            object.close();
            remove(connection, oid);
            connection.commit();
        }
    }

    @Test
    @SuppressWarnings("deprecation")
    void closeTwice(TestDatabase db) throws SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection);
            LargeObject object = new LargeObject(connection, oid, READWRITE, false);
            object.write("0123456789".getBytes(US_ASCII));
            object.close();
            object.close();
            assertEquals((int) oid, object.getOID());
            assertEquals(oid, object.getLongOID());
            assertSqlState("55000", () -> object.read(1));
            assertSqlState("55000", () -> object.read(new byte[1], 0, 1));
            assertSqlState("55000", () -> object.write(new byte[] {1}));
            assertSqlState("55000", () -> object.write(new byte[] {1}, 0, 1));
            assertSqlState("55000", () -> object.seek(0, LargeObject.SEEK_SET));
            assertSqlState("55000", () -> object.seek64(0, LargeObject.SEEK_SET));
            assertSqlState("55000", () -> object.tell());
            assertSqlState("55000", () -> object.tell64());
            assertSqlState("55000", () -> object.size());
            assertSqlState("55000", () -> object.size64());
            assertSqlState("55000", () -> object.truncate(1));
            assertSqlState("55000", () -> object.truncate64(1));
            assertSqlState("55000", () -> object.copy());
            assertSqlState("55000", () -> object.getInputStream());
            assertSqlState("55000", () -> object.getOutputStream());
            remove(connection, oid);
            connection.commit();
        }
    }

    @Test
    void commitOnClose(TestDatabase db) throws SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect();
                Connection peer = db.connect()) {
            connection.setAutoCommit(false);
            JdbcAsserts.update(connection, "CREATE TABLE lob_commit (i int)");
            connection.commit();
            assertEquals("0", JdbcAsserts.queryString(peer,
                    "SELECT count(*) FROM lob_commit"));
            JdbcAsserts.update(connection, "INSERT INTO lob_commit VALUES (1)");
            long oid = create(connection);
            LargeObject committed = new LargeObject(connection, oid, READWRITE, true);
            committed.write(new byte[] {'x'});
            committed.close();
            assertEquals("1", JdbcAsserts.queryString(peer,
                    "SELECT count(*) FROM lob_commit"));
            JdbcAsserts.update(connection, "INSERT INTO lob_commit VALUES (2)");
            long oid2 = create(connection);
            LargeObject plain = new LargeObject(connection, oid2, READWRITE, false);
            plain.write(new byte[] {'y'});
            plain.close();
            assertEquals("1", JdbcAsserts.queryString(peer,
                    "SELECT count(*) FROM lob_commit"));
            connection.rollback();
            assertEquals("1", JdbcAsserts.queryString(peer,
                    "SELECT count(*) FROM lob_commit"));
            remove(connection, oid);
            connection.commit();
        }
    }

    @Test
    void readOnlyMode(TestDatabase db) throws SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection);
            connection.commit();
            LargeObject read1 = new LargeObject(connection, oid, READ, false);
            assertSqlState("55000", () -> read1.write(new byte[] {1}));
            connection.rollback();
            LargeObject read2 = new LargeObject(connection, oid, READ, false);
            assertSqlState("55000",
                    () -> read2.write("0123456789".getBytes(US_ASCII), 2, 3));
            connection.rollback();
            LargeObject read3 = new LargeObject(connection, oid, READ, false);
            assertSqlState("55000", () -> read3.truncate64(1));
            connection.rollback();
            LargeObject read4 = new LargeObject(connection, oid, READ, false);
            assertEquals(0, read4.read(1).length);
            assertEquals(0L, read4.tell64());
            read4.close();
            connection.commit();
            LargeObject write = new LargeObject(connection, oid, WRITE, false);
            assertEquals(0, write.read(1).length);
            write.write("k".getBytes(US_ASCII));
            write.close();
            connection.commit();
            LargeObject both = new LargeObject(connection, oid, READWRITE, false);
            assertArrayEquals("k".getBytes(US_ASCII), both.read(1));
            both.close();
            connection.commit();
            remove(connection, oid);
            connection.commit();
        }
    }

    @Test
    void largeChunk(TestDatabase db) throws SQLException {
        byte[] data = new byte[300000];
        for (int i = 0; i < data.length; i++) {
            data[i] = (byte) ('a' + i % 26);
        }
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection);
            LargeObject object = new LargeObject(connection, oid, READWRITE, false);
            object.write(data);
            assertEquals(300000L, object.size64());
            object.seek(0);
            byte[] actual = object.read(300000);
            assertEquals(300000, actual.length);
            assertArrayEquals(data, actual);
            object.seek(0);
            byte[] buf = new byte[300100];
            assertEquals(300000, object.read(buf, 0, 300000));
            assertArrayEquals(data, Arrays.copyOf(buf, 300000));
            byte[] payload = new byte[2 * 1024 * 1024 + 1];
            for (int i = 0; i < payload.length; i++) {
                payload[i] = (byte) ('A' + i % 26);
            }
            object.write(payload, 3, payload.length - 3);
            assertEquals(300000L + payload.length - 3, object.size64());
            object.seek(300000);
            byte[] big = new byte[payload.length + 8];
            assertEquals(payload.length - 3, object.read(big, 4, payload.length - 3));
            assertArrayEquals(Arrays.copyOfRange(payload, 3, payload.length),
                    Arrays.copyOfRange(big, 4, 4 + payload.length - 3));
            object.close();
            remove(connection, oid);
            connection.commit();
        }
    }

    @Test
    void byteStreamWriter(TestDatabase db) throws SQLException {
        try (BaseConnection connection = (BaseConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection);
            LargeObject object = new LargeObject(connection, oid, READWRITE, false);
            object.write(bytes("abcde".getBytes(US_ASCII)));
            assertEquals(5L, object.size64());
            object.seek(0);
            assertArrayEquals("abcde".getBytes(US_ASCII), object.read(10));
            byte[] repeated = new byte[3000];
            for (int i = 0; i < repeated.length; i++) {
                repeated[i] = (byte) ('0' + i % 10);
            }
            object.write(bytes(repeated));
            assertEquals(3005L, object.size64());
            object.seek(5, LargeObject.SEEK_SET);
            assertArrayEquals(repeated, object.read(3000));
            byte[] payload = new byte[1024 * 1024 + 1];
            for (int i = 0; i < payload.length; i++) {
                payload[i] = (byte) (i % 251);
            }
            object.write(bytes(payload.length + 4, payload));
            assertEquals(3005L + payload.length + 4, object.size64());
            object.seek(3005);
            byte[] padded = object.read(payload.length + 4);
            assertEquals(payload.length + 4, padded.length);
            assertArrayEquals(payload, Arrays.copyOf(padded, payload.length));
            assertArrayEquals(new byte[4],
                    Arrays.copyOfRange(padded, payload.length, payload.length + 4));
            object.close();
            remove(connection, oid);
            connection.commit();
        }
    }

    private static long create(Connection connection) throws SQLException {
        try (Statement statement = connection.createStatement();
                ResultSet result = statement.executeQuery("SELECT pg_catalog.lo_create(0)")) {
            assertTrue(result.next());
            return result.getLong(1);
        }
    }

    private static void remove(Connection connection, long oid) throws SQLException {
        try (Statement statement = connection.createStatement();
                ResultSet result = statement.executeQuery(
                        "SELECT pg_catalog.lo_unlink(" + oid + ")")) {
            assertTrue(result.next());
        }
    }

    private static ByteStreamWriter bytes(byte[] data) {
        return bytes(data.length, data);
    }

    private static ByteStreamWriter bytes(int length, byte[] data) {
        return new ByteStreamWriter() {
            @Override
            public int getLength() {
                return length;
            }

            @Override
            public void writeTo(ByteStreamTarget target) throws IOException {
                try (OutputStream stream = target.getOutputStream()) {
                    stream.write(data);
                }
            }
        };
    }
}
