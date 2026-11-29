package org.stuntgres.xml;

import javax.xml.parsers.DocumentBuilder;
import javax.xml.parsers.DocumentBuilderFactory;
import javax.xml.parsers.ParserConfigurationException;
import javax.xml.parsers.SAXParserFactory;
import javax.xml.stream.XMLInputFactory;
import javax.xml.stream.XMLOutputFactory;
import javax.xml.transform.TransformerFactory;
import javax.xml.transform.sax.SAXTransformerFactory;
import org.xml.sax.SAXException;
import org.xml.sax.XMLReader;
import org.xml.sax.helpers.DefaultHandler;

/** Creates XML parsers and transformers with the JDK defaults, as the legacy option does. */
public class LegacyInsecurePGXmlFactoryFactory implements PGXmlFactoryFactory {
    private static final DefaultHandler SILENT = new DefaultHandler();

    public static final LegacyInsecurePGXmlFactoryFactory INSTANCE =
            new LegacyInsecurePGXmlFactoryFactory();

    private LegacyInsecurePGXmlFactoryFactory() {
    }

    /** Creates a document builder with the provider defaults. */
    @Override
    public DocumentBuilder newDocumentBuilder() throws ParserConfigurationException {
        DocumentBuilder builder = DocumentBuilderFactory.newInstance().newDocumentBuilder();
        builder.setErrorHandler(SILENT);
        return builder;
    }

    /** Creates a transformer factory with the provider defaults. */
    @Override
    public TransformerFactory newTransformerFactory() {
        return TransformerFactory.newInstance();
    }

    /** Creates a SAX transformer factory with the provider defaults. */
    @Override
    public SAXTransformerFactory newSAXTransformerFactory() {
        return (SAXTransformerFactory) TransformerFactory.newInstance();
    }

    /** Creates a streaming input factory with the provider defaults. */
    @Override
    public XMLInputFactory newXMLInputFactory() {
        return XMLInputFactory.newInstance();
    }

    /** Creates a streaming output factory with the provider defaults. */
    @Override
    public XMLOutputFactory newXMLOutputFactory() {
        return XMLOutputFactory.newInstance();
    }

    /** Creates a SAX reader with the provider defaults. */
    @Override
    public XMLReader createXMLReader() throws SAXException {
        try {
            return SAXParserFactory.newInstance().newSAXParser().getXMLReader();
        } catch (ParserConfigurationException failure) {
            throw new SAXException(failure);
        }
    }
}