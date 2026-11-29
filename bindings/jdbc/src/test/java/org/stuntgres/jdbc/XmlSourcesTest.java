package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.io.Reader;
import java.io.StringWriter;
import java.sql.Connection;
import java.sql.SQLException;
import java.sql.SQLXML;
import javax.xml.stream.XMLStreamConstants;
import javax.xml.stream.XMLStreamException;
import javax.xml.stream.XMLStreamReader;
import javax.xml.transform.Source;
import javax.xml.transform.TransformerException;
import javax.xml.transform.TransformerFactory;
import javax.xml.transform.dom.DOMSource;
import javax.xml.transform.sax.SAXSource;
import javax.xml.transform.stax.StAXSource;
import javax.xml.transform.stream.StreamResult;
import javax.xml.transform.stream.StreamSource;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;
import org.w3c.dom.Document;
import org.w3c.dom.Element;
import org.xml.sax.SAXParseException;

/**
 * Records the SQLXML.getSource behavior of pgjdbc 42.7.13 against PostgreSQL 18.6, the
 * part's oracle (R11): the DOM, SAX, StAX and stream sources, the parse and unknown-class
 * SQLStates, and the exact-class dispatch rule.
 */
@DatabaseTest
@ReferenceToo
class XmlSourcesTest {
    private static final String DOCUMENT = "<a><b>1</b><b>2</b></a>";

    @Test
    void dom(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLXML xml = value(conn, DOCUMENT);
            try {
                DOMSource explicit = xml.getSource(DOMSource.class);
                DOMSource implicit = assertInstanceOf(DOMSource.class, xml.getSource(null));
                for (DOMSource source : new DOMSource[] {explicit, implicit}) {
                    Element root = ((Document) source.getNode()).getDocumentElement();
                    assertEquals("a", root.getTagName());
                    Element first = (Element) root.getFirstChild();
                    Element last = (Element) root.getLastChild();
                    assertEquals("b", first.getTagName());
                    assertEquals("1", first.getTextContent());
                    assertEquals("b", last.getTagName());
                    assertEquals("2", last.getTextContent());
                }
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void sax(TestDatabase db) throws SQLException, TransformerException {
        try (Connection conn = db.connect()) {
            SQLXML xml = value(conn, DOCUMENT);
            try {
                SAXSource source = xml.getSource(SAXSource.class);
                assertNotNull(source.getXMLReader());
                assertNotNull(source.getInputSource());
                assertEquals("<?xml version=\"1.0\" encoding=\"UTF-8\"?><a><b>1</b><b>2</b></a>",
                        transform(source));
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void stax(TestDatabase db) throws SQLException, XMLStreamException {
        try (Connection conn = db.connect()) {
            SQLXML xml = value(conn, DOCUMENT);
            try {
                StAXSource source = xml.getSource(StAXSource.class);
                XMLStreamReader reader = source.getXMLStreamReader();
                assertNotNull(reader);
                assertEquals(XMLStreamConstants.START_ELEMENT, reader.next());
                assertEquals("a", reader.getLocalName());
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void stream(TestDatabase db) throws SQLException, IOException {
        try (Connection conn = db.connect()) {
            SQLXML xml = value(conn, DOCUMENT);
            try {
                StreamSource source = xml.getSource(StreamSource.class);
                assertNull(source.getInputStream());
                assertEquals(DOCUMENT, read(source.getReader()));
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void malformed(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLXML xml = value(conn, "not xml");
            try {
                SQLException failure =
                        assertSqlState("22000", () -> xml.getSource(DOMSource.class));
                assertInstanceOf(SAXParseException.class, failure.getCause());
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void doctype(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLXML xml = value(conn, "<!DOCTYPE foo><foo/>");
            try {
                SQLException failure =
                        assertSqlState("22000", () -> xml.getSource(DOMSource.class));
                SAXParseException cause =
                        assertInstanceOf(SAXParseException.class, failure.getCause());
                assertTrue(cause.getMessage().contains("DOCTYPE"));
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void unknownClass(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLXML xml = value(conn, DOCUMENT);
            try {
                assertSqlState("07006", () -> xml.getSource(DerivedStreamSource.class));
            } finally {
                xml.free();
            }
        }
    }

    private static SQLXML value(Connection conn, String text) throws SQLException {
        SQLXML xml = conn.createSQLXML();
        xml.setString(text);
        return xml;
    }

    private static String transform(Source source) throws TransformerException {
        StringWriter writer = new StringWriter();
        TransformerFactory.newInstance().newTransformer().transform(source,
                new StreamResult(writer));
        return writer.toString();
    }

    private static String read(Reader reader) throws IOException {
        StringWriter writer = new StringWriter();
        reader.transferTo(writer);
        return writer.toString();
    }

    private static final class DerivedStreamSource extends StreamSource {
    }
}