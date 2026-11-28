package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by NOTIFY-01-API. */
abstract class ConnNotifications extends ConnCopyState {
    ConnNotifications(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
