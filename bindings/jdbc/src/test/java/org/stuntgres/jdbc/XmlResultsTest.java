package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.IOException;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLXML;
import javax.xml.parsers.DocumentBuilderFactory;
import javax.xml.parsers.ParserConfigurationException;
import javax.xml.stream.XMLStreamException;
import javax.xml.stream.XMLStreamWriter;
import javax.xml.transform.Result;
import javax.xml.transform.dom.DOMResult;
import javax.xml.transform.sax.SAXResult;
import javax.xml.transform.stax.StAXResult;
import javax.xml.transform.stream.StreamResult;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;
import org.w3c.dom.Document;
import org.w3c.dom.Element;
import org.xml.sax.ContentHandler;
import org.xml.sax.SAXException;
import org.xml.sax.helpers.AttributesImpl;

/**
 * Records the SQLXML.setResult behavior of pgjdbc 42.7.13 against PostgreSQL 18.6, the
 * module's oracle: each result type collects its text for getString(), and the DOM cases
 * also pass that text through a real XML parameter.
 */
@DatabaseTest
@ReferenceToo
class XmlResultsTest {
    // pgjdbc 42.7.13: setResult(DOMResult.class), never written, then getString().
    private static final String DECLARATION =
            "<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"no\"?>";
    // pgjdbc 42.7.13: setResult(DOMResult.class) over a Document with root <a>1</a>, getString().
    private static final String DOCUMENT = DECLARATION + "<a>1</a>";
    // pgjdbc 42.7.13: setResult(SAXResult.class) writing <a>1</a> through the handler, getString().
    private static final String SAX_DOCUMENT =
            "<?xml version=\"1.0\" encoding=\"UTF-8\"?><a>1</a>";
    // pgjdbc 42.7.13: setResult(StreamResult.class), or StAXResult without writeStartDocument,
    // then getString().
    private static final String PLAIN = "<a>1</a>";

    @Test
    void dom(TestDatabase db) throws SQLException, ParserConfigurationException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                DOMResult result = xml.setResult(DOMResult.class);
                result.setNode(document());
                assertEquals(DOCUMENT, xml.getString());
                assertEquals(DOCUMENT, roundTrip(conn, xml));
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void domDefault(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                Result result = xml.setResult(null);
                assertTrue(result instanceof DOMResult);
                assertEquals(DECLARATION, xml.getString());
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void sax(TestDatabase db) throws SQLException, SAXException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                SAXResult result = xml.setResult(SAXResult.class);
                ContentHandler handler = result.getHandler();
                handler.startDocument();
                handler.startElement("", "a", "a", new AttributesImpl());
                handler.characters("1".toCharArray(), 0, 1);
                handler.endElement("", "a", "a");
                handler.endDocument();
                assertEquals(SAX_DOCUMENT, xml.getString());
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void stax(TestDatabase db) throws SQLException, XMLStreamException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                StAXResult result = xml.setResult(StAXResult.class);
                XMLStreamWriter writer = result.getXMLStreamWriter();
                writer.writeStartElement("a");
                writer.writeCharacters("1");
                writer.writeEndElement();
                writer.flush();
                assertEquals(PLAIN, xml.getString());
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void stream(TestDatabase db) throws SQLException, IOException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                StreamResult result = xml.setResult(StreamResult.class);
                result.getWriter().write(PLAIN);
                result.getWriter().flush();
                assertEquals(PLAIN, xml.getString());
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void unknownClass(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLXML xml = conn.createSQLXML();
            try {
                assertSqlState("07006", () -> xml.setResult(ForeignDomResult.class));
            } finally {
                xml.free();
            }
        }
    }

    @Test
    void unwritten(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLXML requested = conn.createSQLXML();
            try {
                requested.setResult(DOMResult.class);
                assertEquals(DECLARATION, requested.getString());
                assertEquals(DECLARATION, roundTrip(conn, requested));
            } finally {
                requested.free();
            }

            SQLXML empty = conn.createSQLXML();
            try {
                assertSqlState("55000", () -> roundTrip(conn, empty));
            } finally {
                empty.free();
            }
        }
    }

    private static Document document() throws ParserConfigurationException {
        Document document = DocumentBuilderFactory.newInstance().newDocumentBuilder().newDocument();
        Element root = document.createElement("a");
        root.setTextContent("1");
        document.appendChild(root);
        return document;
    }

    private static String roundTrip(Connection conn, SQLXML xml) throws SQLException {
        try (PreparedStatement statement = conn.prepareStatement("SELECT ?::xml::text")) {
            statement.setObject(1, xml);
            try (ResultSet result = statement.executeQuery()) {
                assertTrue(result.next());
                return result.getString(1);
            }
        }
    }

    /** A DOMResult subclass, which setResult must reject as an unknown exact class. */
    private static final class ForeignDomResult extends DOMResult {
    }
}