package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CONN-06-VALID. */
abstract class ConnValid extends ConnSettings {
    ConnValid(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
