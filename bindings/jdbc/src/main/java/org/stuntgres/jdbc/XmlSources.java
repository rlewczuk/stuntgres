package org.stuntgres.jdbc;

import java.io.StringReader;
import java.sql.SQLException;
import javax.xml.parsers.DocumentBuilder;
import javax.xml.stream.XMLInputFactory;
import javax.xml.stream.XMLStreamReader;
import javax.xml.transform.Source;
import javax.xml.transform.dom.DOMSource;
import javax.xml.transform.sax.SAXSource;
import javax.xml.transform.stax.StAXSource;
import javax.xml.transform.stream.StreamSource;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;
import org.stuntgres.xml.PGXmlFactoryFactory;
import org.w3c.dom.Document;
import org.xml.sax.InputSource;
import org.xml.sax.XMLReader;

/**
 * Owned by XML-02B-SOURCES: parses SQLXML text into a source through the connection's XML
 * factories. Dispatch is by the exact source class, as in pgjdbc 42.7.13, so a subclass of a
 * supported class is unknown.
 */
final class XmlSources {
    private XmlSources() {
    }

    /**
     * Creates a source of the requested exact class over the XML text. A {@code null} type
     * yields a {@link DOMSource}.
     *
     * <p>A parse or construction failure raises SQLState {@code 22000}; a class that is not
     * {@code DOMSource}, {@code SAXSource}, {@code StreamSource} or {@code StAXSource} raises
     * SQLState {@code 07006}.
     *
     * @param factories the connection's XML factories
     * @param data the XML text, not null
     * @param type the exact source class, or null for a DOM source
     * @param <T> the source type
     * @return a new source over the text
     * @throws SQLException with SQLState 22000 on a parse failure, or 07006 for an
     *     unsupported class
     */
    static <T extends Source> T create(PGXmlFactoryFactory factories, String data, Class<T> type)
            throws SQLException {
        try {
            if (type == null || DOMSource.class.equals(type)) {
                DocumentBuilder builder = factories.newDocumentBuilder();
                Document document = builder.parse(new InputSource(new StringReader(data)));
                @SuppressWarnings("unchecked")
                T source = (T) new DOMSource(document);
                return source;
            }
            if (SAXSource.class.equals(type)) {
                XMLReader reader = factories.createXMLReader();
                return type.cast(new SAXSource(reader, new InputSource(new StringReader(data))));
            }
            if (StreamSource.class.equals(type)) {
                return type.cast(new StreamSource(new StringReader(data)));
            }
            if (StAXSource.class.equals(type)) {
                XMLInputFactory inputFactory = factories.newXMLInputFactory();
                XMLStreamReader reader =
                        inputFactory.createXMLStreamReader(new StringReader(data));
                return type.cast(new StAXSource(reader));
            }
        } catch (Exception failure) {
            throw new PSQLException("Unable to parse the XML data.", PSQLState.DATA_ERROR,
                    failure);
        }
        throw new PSQLException("Unsupported XML source class: " + type,
                PSQLState.INVALID_PARAMETER_TYPE);
    }
}