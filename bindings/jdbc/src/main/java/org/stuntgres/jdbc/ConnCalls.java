package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CALL-01-PREPARE. */
abstract class ConnCalls extends ConnVersionCheck {
    ConnCalls(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
