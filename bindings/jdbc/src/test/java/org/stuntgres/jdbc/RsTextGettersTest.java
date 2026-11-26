package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.io.InputStream;
import java.io.Reader;
import java.io.StringWriter;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class RsTextGettersTest {
    @Test
    void getStringIsTheText(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(
                        "SELECT true, 'abc'::char(5), 'ab'::bytea, 1.50::numeric")) {
            assertTrue(rows.next());
            assertEquals("t", rows.getString(1));
            assertEquals("abc  ", rows.getString(2));
            assertEquals("\\x6162", rows.getString(3));
            assertEquals("1.50", rows.getString(4));
        }
    }

    @Test
    void getBytes(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 'ab'::bytea, 'ż'::text, ''::bytea")) {
            assertTrue(rows.next());
            assertArrayEquals(new byte[] {0x61, 0x62}, rows.getBytes(1));
            assertArrayEquals(new byte[] {(byte) 0xc5, (byte) 0xbc}, rows.getBytes(2));
            assertArrayEquals(new byte[0], rows.getBytes(3));
            assertFalse(rows.wasNull());
        }
    }

    @Test
    @Deprecated
    void streams(TestDatabase db) throws SQLException, IOException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 'aż'::text, 'ab'::bytea")) {
            assertTrue(rows.next());
            assertBytes(rows.getAsciiStream(1), new byte[] {'a', '?'});
            byte[] utf8 = {'a', (byte) 0xc5, (byte) 0xbc};
            assertBytes(rows.getUnicodeStream(1), utf8);
            assertBytes(rows.getBinaryStream(1), utf8);
            assertBytes(rows.getBinaryStream(2), new byte[] {0x61, 0x62});
            assertCharacters(rows.getCharacterStream(1), "aż");
        }
    }

    @Test
    @Deprecated
    void nullValues(TestDatabase db) throws SQLException, IOException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT NULL::text AS n, ''::text AS present")) {
            assertTrue(rows.next());
            assertNull(rows.getString(1));
            assertTrue(rows.wasNull());
            assertEquals("", rows.getString("present"));
            assertFalse(rows.wasNull());
            assertNull(rows.getBytes("n"));
            assertTrue(rows.wasNull());
            assertArrayEquals(new byte[0], rows.getBytes(2));
            assertFalse(rows.wasNull());
            assertNull(rows.getAsciiStream(1));
            assertTrue(rows.wasNull());
            assertBytes(rows.getAsciiStream("present"), new byte[0]);
            assertFalse(rows.wasNull());
            assertNull(rows.getUnicodeStream("n"));
            assertTrue(rows.wasNull());
            assertBytes(rows.getUnicodeStream(2), new byte[0]);
            assertFalse(rows.wasNull());
            assertNull(rows.getBinaryStream(1));
            assertTrue(rows.wasNull());
            assertBytes(rows.getBinaryStream("present"), new byte[0]);
            assertFalse(rows.wasNull());
            assertNull(rows.getCharacterStream("n"));
            assertTrue(rows.wasNull());
            assertCharacters(rows.getCharacterStream(2), "");
            assertFalse(rows.wasNull());
        }
    }

    @Test
    @Deprecated
    void byLabel(TestDatabase db) throws SQLException, IOException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(
                        "SELECT 'aż'::text AS \"Mixed\", 'ab'::bytea AS payload")) {
            assertTrue(rows.next());
            assertEquals("aż", rows.getString("MIXED"));
            assertArrayEquals(new byte[] {0x61, 0x62}, rows.getBytes("payload"));
            assertBytes(rows.getAsciiStream("Mixed"), new byte[] {'a', '?'});
            assertBytes(rows.getUnicodeStream("mixed"), new byte[] {'a', (byte) 0xc5, (byte) 0xbc});
            assertBytes(rows.getBinaryStream("payload"), new byte[] {0x61, 0x62});
            assertCharacters(rows.getCharacterStream("mixed"), "aż");
            assertGetterError("42703", () -> rows.getString("missing"));
            assertGetterError("42703", () -> rows.getBytes("missing"));
            assertGetterError("42703", () -> rows.getAsciiStream("missing"));
            assertGetterError("42703", () -> rows.getUnicodeStream("missing"));
            assertGetterError("42703", () -> rows.getBinaryStream("missing"));
            assertGetterError("42703", () -> rows.getCharacterStream("missing"));
            assertFalse(rows.wasNull());
        }
    }

    @Test
    void cursorAndIndexErrors(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT NULL::text AS value")) {
            assertGetterError("24000", () -> rows.getString(1));
            assertGetterError("24000", () -> rows.getString("value"));
            assertTrue(rows.next());
            assertNull(rows.getString(1));
            assertGetterError("22023", () -> rows.getString(0));
            assertGetterError("22023", () -> rows.getString(2));
            assertTrue(rows.wasNull());
            assertFalse(rows.next());
            assertGetterError("24000", () -> rows.getString(1));
        }
    }

    @Test
    void closedResult(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            ResultSet rows = stmt.executeQuery("SELECT 'open'::text AS value");
            try (rows) {
                assertTrue(rows.next());
                assertEquals("open", rows.getString("value"));
                rows.close();
                assertGetterError("55000", () -> rows.getString(1));
                assertGetterError("55000", () -> rows.getString("value"));
                assertGetterError("55000", () -> rows.getString("missing"));
            }
        }
    }

    private static void assertGetterError(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }

    private static void assertBytes(InputStream input, byte[] expected) throws IOException {
        try (input) {
            assertArrayEquals(expected, input.readAllBytes());
        }
    }

    private static void assertCharacters(Reader input, String expected) throws IOException {
        try (input) {
            StringWriter output = new StringWriter();
            input.transferTo(output);
            assertEquals(expected, output.toString());
        }
    }
}
