package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by JDBC-DESIGN-FEATURES. */
abstract class ConnFeatures extends ConnMetaData {
    ConnFeatures(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
