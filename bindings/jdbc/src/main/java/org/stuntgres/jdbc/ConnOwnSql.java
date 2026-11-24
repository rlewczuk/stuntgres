package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CONN-01B-EXEC. */
abstract class ConnOwnSql extends ConnCore {
    ConnOwnSql(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
