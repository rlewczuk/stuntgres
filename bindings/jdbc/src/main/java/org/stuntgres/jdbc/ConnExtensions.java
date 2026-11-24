package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CONN-08-WRAPPER. */
abstract class ConnExtensions extends ConnFactories {
    ConnExtensions(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
