package org.stuntgres.jdbc;

import java.io.StringWriter;
import java.sql.SQLException;
import javax.xml.stream.XMLOutputFactory;
import javax.xml.stream.XMLStreamException;
import javax.xml.stream.XMLStreamWriter;
import javax.xml.transform.Result;
import javax.xml.transform.Transformer;
import javax.xml.transform.TransformerException;
import javax.xml.transform.TransformerFactory;
import javax.xml.transform.dom.DOMResult;
import javax.xml.transform.dom.DOMSource;
import javax.xml.transform.sax.SAXResult;
import javax.xml.transform.sax.SAXTransformerFactory;
import javax.xml.transform.sax.TransformerHandler;
import javax.xml.transform.stax.StAXResult;
import javax.xml.transform.stream.StreamResult;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;
import org.stuntgres.xml.PGXmlFactoryFactory;

/**
 * A factory of the result objects that collect SQLXML text, remembering the writer or
 * transformer each result needs to produce that text.
 */
final class XmlResults {
    private XmlResults() {
    }

    static <T extends Result> T create(PGXmlFactoryFactory factories, Class<T> type)
            throws SQLException {
        if (type == null || DOMResult.class.equals(type)) {
            @SuppressWarnings("unchecked")
            T result = (T) new DomValue(factories.newTransformerFactory());
            return result;
        }
        if (SAXResult.class.equals(type)) {
            try {
                SAXTransformerFactory factory = factories.newSAXTransformerFactory();
                TransformerHandler handler = factory.newTransformerHandler();
                StringWriter writer = new StringWriter();
                handler.setResult(new StreamResult(writer));
                return type.cast(new SaxValue(handler, writer));
            } catch (TransformerException failure) {
                throw new PSQLException("Unable to create a SAX result for SQLXML.",
                        PSQLState.UNEXPECTED_ERROR, failure);
            }
        }
        if (StreamResult.class.equals(type)) {
            return type.cast(new StreamValue(new StringWriter()));
        }
        if (StAXResult.class.equals(type)) {
            StringWriter writer = new StringWriter();
            try {
                XMLOutputFactory factory = factories.newXMLOutputFactory();
                return type.cast(new StaxValue(writer, factory.createXMLStreamWriter(writer)));
            } catch (XMLStreamException failure) {
                throw new PSQLException("Unable to create a StAX result for SQLXML.",
                        PSQLState.UNEXPECTED_ERROR, failure);
            }
        }
        throw new PSQLException("Unsupported XML result class: " + type,
                PSQLState.INVALID_PARAMETER_TYPE);
    }

    static String text(Result result) throws SQLException {
        if (result instanceof PendingResult pending) {
            return pending.text();
        }
        throw new PSQLException(
                "Unsupported XML result class: "
                        + (result == null ? "null" : result.getClass().getName()),
                PSQLState.INVALID_PARAMETER_TYPE);
    }

    /** A result that can produce the SQLXML text collected through it. */
    private interface PendingResult {
        String text() throws SQLException;
    }

    /** A DOM result that transforms its node with the factory captured at creation. */
    private static final class DomValue extends DOMResult implements PendingResult {
        private final TransformerFactory factory;

        DomValue(TransformerFactory factory) {
            super();
            this.factory = factory;
        }

        @Override
        public String text() throws SQLException {
            try {
                Transformer transformer = factory.newTransformer();
                StringWriter writer = new StringWriter();
                transformer.transform(new DOMSource(getNode()), new StreamResult(writer));
                return writer.toString();
            } catch (TransformerException failure) {
                throw new PSQLException("Unable to convert the DOM result to SQLXML text.",
                        PSQLState.DATA_ERROR, failure);
            }
        }
    }

    /** A SAX result that reads the writer its handler was given. */
    private static final class SaxValue extends SAXResult implements PendingResult {
        private final StringWriter writer;

        SaxValue(TransformerHandler handler, StringWriter writer) {
            super(handler);
            this.writer = writer;
        }

        @Override
        public String text() {
            return writer.toString();
        }
    }

    /** A stream result that reads the writer it was given. */
    private static final class StreamValue extends StreamResult implements PendingResult {
        private final StringWriter writer;

        StreamValue(StringWriter writer) {
            super(writer);
            this.writer = writer;
        }

        @Override
        public String text() {
            return writer.toString();
        }
    }

    /** A StAX result that reads the writer behind its stream writer. */
    private static final class StaxValue extends StAXResult implements PendingResult {
        private final StringWriter writer;

        StaxValue(StringWriter writer, XMLStreamWriter stream) {
            super(stream);
            this.writer = writer;
        }

        @Override
        public String text() {
            return writer.toString();
        }
    }
}