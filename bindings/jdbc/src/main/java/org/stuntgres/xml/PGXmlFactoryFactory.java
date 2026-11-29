package org.stuntgres.xml;

import javax.xml.parsers.DocumentBuilder;
import javax.xml.parsers.ParserConfigurationException;
import javax.xml.stream.XMLInputFactory;
import javax.xml.stream.XMLOutputFactory;
import javax.xml.transform.TransformerFactory;
import javax.xml.transform.sax.SAXTransformerFactory;
import org.xml.sax.SAXException;
import org.xml.sax.XMLReader;

/** Creates the XML parsers and transformers the driver hands to callers. */
public interface PGXmlFactoryFactory {
    /**
     * Creates a document builder.
     *
     * @return a new document builder
     * @throws ParserConfigurationException when the parser cannot be configured
     */
    DocumentBuilder newDocumentBuilder() throws ParserConfigurationException;

    /**
     * Creates a transformer factory.
     *
     * @return a new transformer factory
     */
    TransformerFactory newTransformerFactory();

    /**
     * Creates a SAX transformer factory.
     *
     * @return a new SAX transformer factory
     */
    SAXTransformerFactory newSAXTransformerFactory();

    /**
     * Creates a streaming XML input factory.
     *
     * @return a new XML input factory
     */
    XMLInputFactory newXMLInputFactory();

    /**
     * Creates a streaming XML output factory.
     *
     * @return a new XML output factory
     */
    XMLOutputFactory newXMLOutputFactory();

    /**
     * Creates a SAX reader.
     *
     * @return a new XML reader
     * @throws SAXException when the parser cannot be created or configured
     */
    XMLReader createXMLReader() throws SAXException;
}