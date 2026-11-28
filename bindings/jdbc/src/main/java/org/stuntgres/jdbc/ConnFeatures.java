package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Last class of the connection feature chain; {@link PgConnection} extends it. */
abstract class ConnFeatures extends ConnControl {
    ConnFeatures(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
