package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by COPY-01A-IN. */
abstract class ConnCopyState extends ConnXml {
    ConnCopyState(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
