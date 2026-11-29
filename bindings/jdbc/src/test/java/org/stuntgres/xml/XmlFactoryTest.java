package org.stuntgres.xml;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.StringReader;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Arrays;
import java.util.Map;
import java.util.stream.Collectors;
import javax.xml.XMLConstants;
import javax.xml.parsers.DocumentBuilder;
import javax.xml.parsers.ParserConfigurationException;
import javax.xml.stream.XMLInputFactory;
import javax.xml.stream.XMLOutputFactory;
import javax.xml.stream.XMLStreamConstants;
import javax.xml.stream.XMLStreamException;
import javax.xml.stream.XMLStreamReader;
import javax.xml.transform.TransformerFactory;
import javax.xml.transform.sax.SAXTransformerFactory;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.stuntgres.testing.UnitTest;
import org.w3c.dom.Document;
import org.xml.sax.InputSource;
import org.xml.sax.SAXException;
import org.xml.sax.SAXParseException;
import org.xml.sax.XMLReader;
import org.xml.sax.helpers.DefaultHandler;

/**
 * XML factory contracts with literals recorded from pgjdbc 42.7.13 by the probe
 * {@code .cswd/tmp/JDBC-XML-01-FACTORY/probe/Probe.java} (JDK 17); the throwaway
 * {@code .cswd/tmp/JDBC-XML-01-FACTORY/prototype/Proto.java} independently reproduced the
 * same observations with the planned configuration.
 */
@UnitTest
class XmlFactoryTest {
    private static final String DOCTYPE_DOCUMENT = "<!DOCTYPE root><root/>";
    private static final String INTERNAL_DTD_DOCUMENT =
            "<!DOCTYPE root [<!ELEMENT root ANY>]><root/>";

    @Test
    void doctypeRejected() {
        PGXmlFactoryFactory factory = DefaultPGXmlFactoryFactory.INSTANCE;
        assertThrows(SAXParseException.class, () -> factory.newDocumentBuilder()
                .parse(new InputSource(new StringReader(DOCTYPE_DOCUMENT))));
        assertThrows(SAXParseException.class, () -> {
            XMLReader reader = factory.createXMLReader();
            reader.setContentHandler(new DefaultHandler());
            reader.parse(new InputSource(new StringReader(DOCTYPE_DOCUMENT)));
        });
    }

    @Test
    void noExternalEntities(@TempDir Path tempDir) throws Exception {
        Path secretFile = tempDir.resolve("secret.txt");
        Files.writeString(secretFile, "TOPSECRET");
        String document = "<!DOCTYPE root [<!ENTITY xxe SYSTEM \"" + secretFile.toUri()
                + "\">]><root>&xxe;</root>";
        StringBuilder text = new StringBuilder();
        assertThrows(XMLStreamException.class, () -> {
            XMLStreamReader reader = DefaultPGXmlFactoryFactory.INSTANCE
                    .newXMLInputFactory()
                    .createXMLStreamReader(new StringReader(document));
            while (reader.hasNext()) {
                if (reader.next() == XMLStreamConstants.CHARACTERS) {
                    text.append(reader.getText());
                }
            }
        });
        assertFalse(text.toString().contains("TOPSECRET"));
    }

    @Test
    void transformerSecure() throws Exception {
        TransformerFactory transformerFactory =
                DefaultPGXmlFactoryFactory.INSTANCE.newTransformerFactory();
        assertTrue(transformerFactory.getFeature(XMLConstants.FEATURE_SECURE_PROCESSING));
        assertEquals("", transformerFactory.getAttribute(XMLConstants.ACCESS_EXTERNAL_DTD));
        assertEquals("",
                transformerFactory.getAttribute(XMLConstants.ACCESS_EXTERNAL_STYLESHEET));
        SAXTransformerFactory saxTransformerFactory =
                DefaultPGXmlFactoryFactory.INSTANCE.newSAXTransformerFactory();
        assertTrue(saxTransformerFactory.getFeature(XMLConstants.FEATURE_SECURE_PROCESSING));
        assertEquals("", saxTransformerFactory.getAttribute(XMLConstants.ACCESS_EXTERNAL_DTD));
        assertEquals("",
                saxTransformerFactory.getAttribute(XMLConstants.ACCESS_EXTERNAL_STYLESHEET));
    }

    @Test
    void legacy() throws Exception {
        Document document = LegacyInsecurePGXmlFactoryFactory.INSTANCE.newDocumentBuilder()
                .parse(new InputSource(new StringReader(INTERNAL_DTD_DOCUMENT)));
        assertEquals("root", document.getDocumentElement().getNodeName());
    }

    @Test
    void surface() {
        Method[] methods = PGXmlFactoryFactory.class.getDeclaredMethods();
        assertEquals(6, methods.length);
        Map<String, Method> byName = Arrays.stream(methods)
                .collect(Collectors.toMap(Method::getName, method -> method));
        assertMethod(byName, "newDocumentBuilder", DocumentBuilder.class,
                ParserConfigurationException.class);
        assertMethod(byName, "newTransformerFactory", TransformerFactory.class);
        assertMethod(byName, "newSAXTransformerFactory", SAXTransformerFactory.class);
        assertMethod(byName, "newXMLInputFactory", XMLInputFactory.class);
        assertMethod(byName, "newXMLOutputFactory", XMLOutputFactory.class);
        assertMethod(byName, "createXMLReader", XMLReader.class, SAXException.class);
    }

    private static void assertMethod(Map<String, Method> byName, String name,
            Class<?> returnType, Class<?>... declaredExceptions) {
        Method method = byName.get(name);
        assertNotNull(method, name);
        assertEquals(0, method.getParameterCount(), name);
        assertTrue(Modifier.isPublic(method.getModifiers()), name);
        assertTrue(Modifier.isAbstract(method.getModifiers()), name);
        assertEquals(returnType, method.getReturnType(), name);
        assertArrayEquals(declaredExceptions, method.getExceptionTypes(), name);
    }
}