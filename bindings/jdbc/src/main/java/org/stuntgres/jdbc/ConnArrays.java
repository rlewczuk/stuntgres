package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by ARRAY-03-JDBC. */
abstract class ConnArrays extends ConnValid {
    ConnArrays(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
