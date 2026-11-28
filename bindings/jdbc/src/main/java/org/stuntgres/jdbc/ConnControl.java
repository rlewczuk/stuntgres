package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CONTROL-01-API. */
abstract class ConnControl extends ConnNotifications {
    ConnControl(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
