package org.stuntgres.jdbc;

import java.sql.SQLException;
import javax.xml.transform.Result;
import org.stuntgres.xml.PGXmlFactoryFactory;

/** Owned by XML-02C-RESULTS: collects SQLXML text through a result. */
final class XmlResults {
    private XmlResults() {
    }

    static <T extends Result> T create(PGXmlFactoryFactory factories, Class<T> type)
            throws SQLException {
        throw Errors.notImplemented(XmlResults.class, "create(PGXmlFactoryFactory, Class)");
    }
}