package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CONN-05-SESSION. */
abstract class ConnSettings extends ConnAutosave {
    ConnSettings(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
