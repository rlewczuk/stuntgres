package org.stuntgres.jdbc;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.io.InputStream;
import java.io.Reader;
import java.sql.Clob;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import org.junit.jupiter.api.Test;
import org.stuntgres.largeobject.LargeObject;
import org.stuntgres.largeobject.LargeObjectManager;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

// pgjdbc 42.7.13 against PostgreSQL 18.6, .cswd/tmp/JDBC-LOB-03B-CLOB/probe.out
// (PgClobProbe.java, never committed): the comment on each assertion names the probe
// line behind its literal, as in PgBlobTest.
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class PgClobTest {
    private static final String TEN = "0123456789";
    private static final String NON_ASCII = "za\u017c\u00f3\u0142\u0107";

    @Test
    void read(TestDatabase db) throws IOException, SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            long oid = create(connection, TEN);
            PgClob clob = new PgClob(connection, oid);
            assertEquals(oid, clob.oid());                                    // helper, not a probe
            assertEquals(10L, clob.length());                                  // probe 3
            assertEquals("01234", clob.getSubString(1, 5));                    // probe 4
            assertEquals("123", clob.getSubString(2, 3));                      // probe 5
            assertEquals("", clob.getSubString(11, 1));                        // probe 6
            assertEquals("", clob.getSubString(1, 0));                         // probe 7
            assertEquals(TEN, clob.getSubString(1, 100));                      // probe 8
            assertEquals("", clob.getSubString(1, -1));                        // probe 11
            assertSqlState(PSQLException.class, "22023",
                    () -> clob.getSubString(0, 5));                            // probe 9
            assertSqlState(PSQLException.class, "22023",
                    () -> clob.getSubString(-1, 5));                           // probe 10
            try (Reader reader = clob.getCharacterStream()) {
                assertEquals(TEN, readAll(reader));                            // probe 12
            }
            try (InputStream in = clob.getAsciiStream()) {
                assertArrayEquals(TEN.getBytes(UTF_8), in.readAllBytes());     // probe 13
            }
            assertEquals(10L, clob.length());   // the position checks sent no SQL; object intact
        }
    }

    @Test
    void nonAscii(TestDatabase db) throws IOException, SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            PgClob clob = new PgClob(connection, create(connection, NON_ASCII));
            assertEquals(10L, clob.length());                                  // probe 15
            assertEquals(NON_ASCII, clob.getSubString(1, 10));                 // probe 16
            assertEquals("za\u017c\ufffd", clob.getSubString(1, 5));           // probe 17
            assertEquals("\u017c\u00f3\u0142\u0107", clob.getSubString(3, 8)); // probe 18
            assertEquals("z", clob.getSubString(1, 1));                        // probe 19
            assertEquals("a", clob.getSubString(2, 1));                        // probe 20
            assertEquals("\ufffd", clob.getSubString(3, 1));                   // probe 21
            assertEquals("\ufffd\ufffd", clob.getSubString(4, 2));             // probe 22
            try (Reader reader = clob.getCharacterStream()) {
                String text = readAll(reader);
                assertEquals(NON_ASCII, text);                                 // probe 23
                assertEquals(6, text.length());                                // probe 23 (chars=6)
            }
            try (InputStream in = clob.getAsciiStream()) {
                assertArrayEquals(NON_ASCII.getBytes(UTF_8), in.readAllBytes()); // probe 24
            }
        }
    }

    @Test
    void rejected(TestDatabase db) throws IOException, SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            Clob clob = new PgClob(connection, create(connection, TEN));
            Clob other = new PgClob(connection, create(connection, TEN));
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> clob.setString(1, "x"));                             // probe 27
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> clob.setString(1, "x", 0, 1));                       // probe 28
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> clob.setAsciiStream(1));                             // probe 29
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> clob.setCharacterStream(1));                         // probe 30
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> clob.getCharacterStream(1, 2));                      // probe 31
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> clob.position("x", 1));                              // probe 32
            assertSqlState(SQLFeatureNotSupportedException.class, "0A000",
                    () -> clob.position(other, 1));                            // probe 33
            clob.free();
            assertSqlState(PSQLException.class, "55000",
                    () -> clob.setString(1, "x"));                             // probe 36
            assertSqlState(PSQLException.class, "55000",
                    () -> clob.setString(1, "x", 0, 1));                       // probe 37
            assertSqlState(PSQLException.class, "55000",
                    () -> clob.setAsciiStream(1));                             // probe 38
            assertSqlState(PSQLException.class, "55000",
                    () -> clob.setCharacterStream(1));                         // probe 39
            assertSqlState(PSQLException.class, "55000",
                    () -> clob.getCharacterStream(1, 2));                      // probe 40
            assertSqlState(PSQLException.class, "55000",
                    () -> clob.position("x", 1));                              // probe 41
            assertSqlState(PSQLException.class, "55000",
                    () -> clob.position(other, 1));                            // probe 42
        }
    }

    @Test
    void truncateAndFree(TestDatabase db) throws IOException, SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.setAutoCommit(false);
            Clob clob = new PgClob(connection, create(connection, TEN));
            clob.truncate(5);
            assertEquals(5L, clob.length());                                   // probe 44
            assertEquals("01234", clob.getSubString(1, 5));                    // probe 45
            assertEquals("01234", clob.getSubString(1, 10));                   // probe 46

            Clob empty = new PgClob(connection, create(connection, TEN));
            empty.truncate(0);
            assertEquals(0L, empty.length());                                  // probe 47
            assertEquals("", empty.getSubString(1, 5));                        // probe 48

            Clob negative = new PgClob(connection, create(connection, TEN));
            assertSqlState(PSQLException.class, "22023",
                    () -> negative.truncate(-1));                              // probe 49
            assertEquals(10L, negative.length());                              // probe 50

            clob.free();
            assertDoesNotThrow(clob::free);                                    // probe 51
            assertSqlState(PSQLException.class, "55000", clob::length);        // probe 52
            assertSqlState(PSQLException.class, "55000",
                    () -> clob.getSubString(1, 1));                            // probe 53
            assertSqlState(PSQLException.class, "55000",
                    clob::getCharacterStream);                                 // probe 54
            assertSqlState(PSQLException.class, "55000",
                    clob::getAsciiStream);                                     // probe 55
        }
    }

    private static String readAll(Reader reader) throws IOException {
        StringBuilder text = new StringBuilder();
        char[] buffer = new char[64];
        for (int n; (n = reader.read(buffer)) != -1;) {
            text.append(buffer, 0, n);
        }
        return text.toString();
    }

    private static long create(PgConnection connection, String payload) throws SQLException {
        LargeObjectManager manager = connection.getLargeObjectAPI();
        long oid = manager.createLO();
        try (LargeObject object = manager.open(oid, LargeObjectManager.READWRITE)) {
            object.write(payload.getBytes(UTF_8));
        }
        return oid;
    }
}