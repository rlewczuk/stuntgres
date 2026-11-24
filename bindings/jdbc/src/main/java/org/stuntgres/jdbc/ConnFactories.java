package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CONN-07-FACTORIES. */
abstract class ConnFactories extends ConnArrays {
    ConnFactories(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
