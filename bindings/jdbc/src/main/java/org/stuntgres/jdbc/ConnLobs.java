package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by LOB-01B-MANAGER. */
abstract class ConnLobs extends ConnCalls {
    ConnLobs(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
