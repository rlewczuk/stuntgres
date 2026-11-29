package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.CallableStatement;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLXML;
import java.sql.Statement;
import java.sql.Types;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

// The SQLXML result and parameter values come from pgjdbc 42.7.13 against PostgreSQL
// 18.6, recorded in get-other.tsv (lines 13, 129, 459, 617, 626, 652: getSQLXML
// returns the column text for any non-NULL cell (xml, text, int4) and null with
// wasNull for SQL NULL; getObject with SQLXML.class admits only xml, else 22023,
// including on a NULL non-xml cell) and set.tsv (lines 39, 990, 991, 992, 3515:
// setSQLXML and setObject bind OID 142 with the value text or SQL NULL, and a value
// with target Types.SQLXML binds its text). A text value that is not well-formed XML
// fails 22000 when a source is built. The tables are read, never copied. updateSQLXML
// is not covered: JDBC-UPD-03B-INSERT is pending.
@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class XmlJdbcTest {
    private static final String XML_ONE = "<a>1</a>";
    private static final String XML_TWO = "<b>2</b>";
    private static final String XML_THREE = "<c>3</c>";
    private static final String TEXT_VALUE = "hello world";
    private static final int INT_VALUE = 7;

    @Test
    void getSQLXML(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            update(conn, "CREATE TABLE xml03_get (id int4, doc xml)",
                    "INSERT INTO xml03_get (id, doc) VALUES (1, '" + XML_ONE
                            + "'), (2, NULL)");
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT doc FROM xml03_get ORDER BY id")) {
                assertTrue(rows.next());
                SQLXML xml = assertInstanceOf(SQLXML.class, rows.getSQLXML(1));
                assertFalse(rows.wasNull());
                assertEquals(XML_ONE, xml.getString());
                assertTrue(rows.next());
                assertNull(rows.getSQLXML(1));
                assertTrue(rows.wasNull());
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT doc FROM xml03_get WHERE id = 1")) {
                assertTrue(rows.next());
                SQLXML xml = rows.getSQLXML("doc");
                assertEquals(XML_ONE, xml.getString());
                assertFalse(rows.wasNull());
            }
        }
    }

    @Test
    void getObject(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            update(conn, "CREATE TABLE xml03_object (id int4, doc xml)",
                    "INSERT INTO xml03_object (id, doc) VALUES (1, '" + XML_ONE
                            + "'), (2, NULL)");
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT doc FROM xml03_object ORDER BY id")) {
                assertTrue(rows.next());
                SQLXML untyped = assertInstanceOf(SQLXML.class, rows.getObject(1));
                assertFalse(rows.wasNull());
                assertEquals(XML_ONE, untyped.getString());
                SQLXML typed = assertInstanceOf(SQLXML.class,
                        rows.getObject(1, SQLXML.class));
                assertFalse(rows.wasNull());
                assertEquals(XML_ONE, typed.getString());
                assertTrue(rows.next());
                assertNull(rows.getObject(1));
                assertTrue(rows.wasNull());
                assertNull(rows.getObject(1, SQLXML.class));
                assertTrue(rows.wasNull());
            }
        }
    }

    @Test
    void notXml(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            update(conn, "CREATE TABLE xml03_notxml (t text, n int4)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO xml03_notxml (t, n) VALUES (?, ?)")) {
                ps.setString(1, TEXT_VALUE);
                ps.setInt(2, INT_VALUE);
                assertEquals(1, ps.executeUpdate());
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery("SELECT t, n FROM xml03_notxml")) {
                assertTrue(rows.next());
                SQLXML text = assertInstanceOf(SQLXML.class, rows.getSQLXML(1));
                assertFalse(rows.wasNull());
                assertEquals(TEXT_VALUE, text.getString());
                assertEquals("7", rows.getSQLXML(2).getString());
                // The text is not a well-formed document, so parsing it fails only here.
                assertSqlState("22000", () -> rows.getSQLXML(1).getSource(null));
                assertSqlState("22023", () -> rows.getObject(1, SQLXML.class));
                assertSqlState("22023", () -> rows.getObject(2, SQLXML.class));
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery("SELECT NULL::text, NULL::int4")) {
                assertTrue(rows.next());
                assertNull(rows.getSQLXML(1));
                assertTrue(rows.wasNull());
                assertNull(rows.getSQLXML(2));
                assertTrue(rows.wasNull());
                // The class admission runs before the NULL result.
                assertSqlState("22023", () -> rows.getObject(1, SQLXML.class));
                assertSqlState("22023", () -> rows.getObject(2, SQLXML.class));
            }
        }
    }

    @Test
    void setSQLXML(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            update(conn, "CREATE TABLE xml03_set (id int4, doc xml)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO xml03_set (id, doc) VALUES (1, ?)")) {
                SQLXML xml = conn.createSQLXML();
                xml.setString(XML_ONE);
                ps.setSQLXML(1, xml);
                assertEquals(1, ps.executeUpdate());
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT doc FROM xml03_set WHERE id = 1")) {
                assertTrue(rows.next());
                assertEquals(XML_ONE, rows.getSQLXML(1).getString());
            }
        }
    }

    @Test
    void setNull(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            update(conn, "CREATE TABLE xml03_null (id int4, doc xml)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO xml03_null (id, doc) VALUES (1, ?)")) {
                ps.setSQLXML(1, null);
                assertEquals(1, ps.executeUpdate());
            }
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO xml03_null (id, doc) VALUES (2, ?)")) {
                SQLXML xml = conn.createSQLXML();
                xml.setString(null);
                ps.setSQLXML(1, xml);
                assertEquals(1, ps.executeUpdate());
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT doc FROM xml03_null ORDER BY id")) {
                assertTrue(rows.next());
                assertNull(rows.getSQLXML(1));
                assertTrue(rows.wasNull());
                assertTrue(rows.next());
                assertNull(rows.getSQLXML(1));
                assertTrue(rows.wasNull());
            }
        }
    }

    @Test
    void setObject(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            update(conn, "CREATE TABLE xml03_object_set (id int4, doc xml)");
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO xml03_object_set (id, doc) VALUES (1, ?)")) {
                SQLXML xml = conn.createSQLXML();
                xml.setString(XML_ONE);
                ps.setObject(1, xml);
                assertEquals(1, ps.executeUpdate());
            }
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO xml03_object_set (id, doc) VALUES (2, ?)")) {
                SQLXML xml = conn.createSQLXML();
                xml.setString(XML_TWO);
                ps.setObject(1, xml, Types.SQLXML);
                assertEquals(1, ps.executeUpdate());
            }
            try (PreparedStatement ps = conn.prepareStatement(
                    "INSERT INTO xml03_object_set (id, doc) VALUES (3, ?)")) {
                ps.setObject(1, XML_THREE, Types.SQLXML);
                assertEquals(1, ps.executeUpdate());
            }
            try (Statement stmt = conn.createStatement();
                    ResultSet rows = stmt.executeQuery(
                            "SELECT doc FROM xml03_object_set ORDER BY id")) {
                assertTrue(rows.next());
                assertEquals(XML_ONE, rows.getSQLXML(1).getString());
                assertTrue(rows.next());
                assertEquals(XML_TWO, rows.getSQLXML(1).getString());
                assertTrue(rows.next());
                assertEquals(XML_THREE, rows.getSQLXML(1).getString());
            }
        }
    }

    @Test
    void callable(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            update(conn, "CREATE FUNCTION xml03_call(OUT x xml) LANGUAGE sql AS $$ "
                    + "SELECT '" + XML_ONE + "'::xml $$");
            try (CallableStatement call = conn.prepareCall("{call xml03_call(?)}")) {
                call.registerOutParameter(1, Types.SQLXML);
                assertFalse(call.execute());
                SQLXML xml = assertInstanceOf(SQLXML.class, call.getSQLXML(1));
                assertFalse(call.wasNull());
                assertEquals(XML_ONE, xml.getString());
            }
        }
    }
}