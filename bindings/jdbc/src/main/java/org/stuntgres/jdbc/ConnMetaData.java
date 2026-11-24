package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by JDBC-DESIGN-METADATA. */
abstract class ConnMetaData extends ConnExtensions {
    ConnMetaData(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
