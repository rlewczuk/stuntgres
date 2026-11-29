package org.stuntgres.jdbc;

import java.sql.SQLException;
import javax.xml.transform.Source;
import org.stuntgres.xml.PGXmlFactoryFactory;

/** Owned by XML-02B-SOURCES: parses SQLXML text into a source. */
final class XmlSources {
    private XmlSources() {
    }

    static <T extends Source> T create(PGXmlFactoryFactory factories, String data, Class<T> type)
            throws SQLException {
        throw Errors.notImplemented(XmlSources.class,
                "create(PGXmlFactoryFactory, String, Class)");
    }
}