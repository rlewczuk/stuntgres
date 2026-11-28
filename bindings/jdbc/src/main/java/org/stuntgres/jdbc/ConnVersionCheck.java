package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by MAKE-01-JAR. */
abstract class ConnVersionCheck extends ConnFeatureRoot {
    ConnVersionCheck(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
