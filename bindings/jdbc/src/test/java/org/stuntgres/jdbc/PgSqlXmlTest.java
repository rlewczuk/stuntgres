package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.Reader;
import java.io.StringWriter;
import java.io.Writer;
import java.nio.charset.StandardCharsets;
import java.sql.Connection;
import java.sql.SQLException;
import java.sql.SQLXML;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

/**
 * Records the SQLXML value behavior of pgjdbc 42.7.13 against PostgreSQL 18.6, the part's
 * oracle (R11). A second read returns the value again, which is the observed pgjdbc
 * behavior (there is no read marker).
 */
@DatabaseTest
@ReferenceToo
class PgSqlXmlTest {
    @Test
    void setGetString(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                xml.setString("<x>a</x>");
                assertEquals("<x>a</x>", xml.getString());
            } finally {
                xml.free();
            }

            SQLXML nullXml = conn.createSQLXML();
            try {
                nullXml.setString(null);
                assertNull(nullXml.getString());
                assertSqlState("55000", () -> nullXml.setString("<y/>"));
            } finally {
                nullXml.free();
            }
        }
    }

    @Test
    void readTwice(TestDatabase db) throws SQLException, IOException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                xml.setString("<x>a</x>");
                assertEquals("<x>a</x>", xml.getString());
                assertEquals("<x>a</x>", xml.getString());
                assertCharacters(xml.getCharacterStream(), "<x>a</x>");
                assertBytes(xml.getBinaryStream(),
                        new byte[] {'<', 'x', '>', 'a', '<', '/', 'x', '>'});
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void writeTwice(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                xml.setString("<x/>");
                assertSqlState("55000", () -> xml.setString("<y/>"));
                assertSqlState("55000", () -> xml.setCharacterStream());
                assertEquals("<x/>", xml.getString());
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void readEmpty(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                assertSqlState("55000", () -> xml.getString());
                assertSqlState("55000", () -> xml.getBinaryStream());
                assertSqlState("55000", () -> xml.getCharacterStream());
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void streams(TestDatabase db) throws SQLException, IOException {
        try (Connection conn = db.connect()) {
            SQLXML characterXml = conn.createSQLXML();
            try {
                try (Writer writer = characterXml.setCharacterStream()) {
                    writer.write("<a>");
                    writer.write("b</a>");
                }
                assertEquals("<a>b</a>", characterXml.getString());
            } finally {
                characterXml.free();
            }

            SQLXML binaryXml = conn.createSQLXML();
            try {
                try (OutputStream output = binaryXml.setBinaryStream()) {
                    output.write("<a>c</a>".getBytes(StandardCharsets.UTF_8));
                }
                assertEquals("<a>c</a>", binaryXml.getString());
            } finally {
                binaryXml.free();
            }
        }
    }

    @Test
    void binaryRead(TestDatabase db) throws SQLException, IOException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                xml.setString("<\u00e4/>");
                assertBytes(xml.getBinaryStream(),
                        new byte[] {0x3c, (byte) 0xc3, (byte) 0xa4, 0x2f, 0x3e});
                assertEquals("<\u00e4/>", xml.getString());
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void freed(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                xml.setString("<x/>");
                xml.free();
                xml.free();
                assertSqlState("55000", () -> xml.getString());
                assertSqlState("55000", () -> xml.getBinaryStream());
                assertSqlState("55000", () -> xml.getCharacterStream());
                assertSqlState("55000", () -> xml.setString(null));
                assertSqlState("55000", () -> xml.setCharacterStream());
                assertSqlState("55000", () -> xml.setBinaryStream());
                assertSqlState("55000", () -> xml.getSource(null));
                assertSqlState("55000", () -> xml.setResult(null));
            } finally {
                xml.free();
            }
        }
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