package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by XML-01-FACTORY. */
abstract class ConnXml extends ConnLobs {
    ConnXml(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
