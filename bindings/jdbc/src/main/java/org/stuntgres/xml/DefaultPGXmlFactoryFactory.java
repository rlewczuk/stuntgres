package org.stuntgres.xml;

import java.io.StringReader;
import javax.xml.XMLConstants;
import javax.xml.parsers.DocumentBuilder;
import javax.xml.parsers.DocumentBuilderFactory;
import javax.xml.parsers.ParserConfigurationException;
import javax.xml.parsers.SAXParserFactory;
import javax.xml.stream.XMLInputFactory;
import javax.xml.stream.XMLOutputFactory;
import javax.xml.transform.TransformerFactory;
import javax.xml.transform.sax.SAXTransformerFactory;
import org.xml.sax.InputSource;
import org.xml.sax.SAXException;
import org.xml.sax.XMLReader;
import org.xml.sax.helpers.DefaultHandler;

/** Creates XML parsers and transformers with the secure defaults of pgjdbc 42.7.13. */
public class DefaultPGXmlFactoryFactory implements PGXmlFactoryFactory {
    private static final String SECURE_PROCESSING = XMLConstants.FEATURE_SECURE_PROCESSING;
    private static final String DISALLOW_DOCTYPE =
            "http://apache.org/xml/features/disallow-doctype-decl";
    private static final String LOAD_EXTERNAL_DTD =
            "http://apache.org/xml/features/nonvalidating/load-external-dtd";
    private static final String EXTERNAL_GENERAL_ENTITIES =
            "http://xml.org/sax/features/external-general-entities";
    private static final String EXTERNAL_PARAMETER_ENTITIES =
            "http://xml.org/sax/features/external-parameter-entities";
    private static final String ACCESS_EXTERNAL_DTD = XMLConstants.ACCESS_EXTERNAL_DTD;
    private static final String ACCESS_EXTERNAL_SCHEMA = XMLConstants.ACCESS_EXTERNAL_SCHEMA;
    private static final String ACCESS_EXTERNAL_STYLESHEET =
            XMLConstants.ACCESS_EXTERNAL_STYLESHEET;
    private static final DefaultHandler SILENT = new DefaultHandler();

    public static final DefaultPGXmlFactoryFactory INSTANCE =
            new DefaultPGXmlFactoryFactory();

    private DefaultPGXmlFactoryFactory() {
    }

    /** Creates a document builder that rejects DOCTYPEs and external entities. */
    @Override
    public DocumentBuilder newDocumentBuilder() throws ParserConfigurationException {
        DocumentBuilderFactory factory = DocumentBuilderFactory.newInstance();
        configureFactory(factory);
        factory.setXIncludeAware(false);
        factory.setExpandEntityReferences(false);
        DocumentBuilder builder = factory.newDocumentBuilder();
        builder.setEntityResolver(
                (publicId, systemId) -> new InputSource(new StringReader("")));
        builder.setErrorHandler(SILENT);
        return builder;
    }

    /** Creates a transformer factory with secure processing and empty external access. */
    @Override
    public TransformerFactory newTransformerFactory() {
        TransformerFactory factory = TransformerFactory.newInstance();
        configureFactory(factory);
        return factory;
    }

    /** Creates a SAX transformer factory with the same secure settings. */
    @Override
    public SAXTransformerFactory newSAXTransformerFactory() {
        SAXTransformerFactory factory = (SAXTransformerFactory) TransformerFactory.newInstance();
        configureFactory(factory);
        return factory;
    }

    /** Creates a streaming input factory without DTD or external-entity support. */
    @Override
    public XMLInputFactory newXMLInputFactory() {
        XMLInputFactory factory = XMLInputFactory.newInstance();
        setPropertyQuietly(factory, XMLInputFactory.SUPPORT_DTD, false);
        setPropertyQuietly(factory, XMLInputFactory.IS_SUPPORTING_EXTERNAL_ENTITIES, false);
        return factory;
    }

    /** Creates a streaming output factory with the provider defaults. */
    @Override
    public XMLOutputFactory newXMLOutputFactory() {
        return XMLOutputFactory.newInstance();
    }

    /** Creates a SAX reader that rejects DOCTYPEs and external entities. */
    @Override
    public XMLReader createXMLReader() throws SAXException {
        XMLReader reader;
        try {
            reader = SAXParserFactory.newInstance().newSAXParser().getXMLReader();
        } catch (ParserConfigurationException failure) {
            throw new SAXException(failure);
        }
        setFeatureQuietly(reader, DISALLOW_DOCTYPE, true);
        setFeatureQuietly(reader, LOAD_EXTERNAL_DTD, false);
        setFeatureQuietly(reader, EXTERNAL_GENERAL_ENTITIES, false);
        setFeatureQuietly(reader, EXTERNAL_PARAMETER_ENTITIES, false);
        reader.setErrorHandler(SILENT);
        return reader;
    }

    private static void configureFactory(Object factory) {
        setFeatureQuietly(factory, SECURE_PROCESSING, true);
        setFeatureQuietly(factory, DISALLOW_DOCTYPE, true);
        setFeatureQuietly(factory, LOAD_EXTERNAL_DTD, false);
        setFeatureQuietly(factory, EXTERNAL_GENERAL_ENTITIES, false);
        setFeatureQuietly(factory, EXTERNAL_PARAMETER_ENTITIES, false);
        setAttributeQuietly(factory, ACCESS_EXTERNAL_DTD, "");
        setAttributeQuietly(factory, ACCESS_EXTERNAL_SCHEMA, "");
        setAttributeQuietly(factory, ACCESS_EXTERNAL_STYLESHEET, "");
    }

    private static void setFeatureQuietly(Object factory, String name, boolean value) {
        try {
            if (factory instanceof DocumentBuilderFactory builderFactory) {
                builderFactory.setFeature(name, value);
            } else if (factory instanceof TransformerFactory transformerFactory) {
                transformerFactory.setFeature(name, value);
            } else if (factory instanceof XMLReader reader) {
                reader.setFeature(name, value);
            }
        } catch (Exception ignored) {
            // A provider that does not know the setting keeps its own default.
        }
    }

    private static void setAttributeQuietly(Object factory, String name, Object value) {
        try {
            if (factory instanceof DocumentBuilderFactory builderFactory) {
                builderFactory.setAttribute(name, value);
            } else if (factory instanceof TransformerFactory transformerFactory) {
                transformerFactory.setAttribute(name, value);
            }
        } catch (Exception ignored) {
            // A provider that does not know the attribute keeps its own default.
        }
    }

    private static void setPropertyQuietly(Object factory, String name, Object value) {
        try {
            if (factory instanceof XMLInputFactory inputFactory) {
                inputFactory.setProperty(name, value);
            }
        } catch (Exception ignored) {
            // A provider that does not know the property keeps its own default.
        }
    }
}