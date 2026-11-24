package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CONN-01A-OPEN-CLOSE. */
abstract class ConnCore extends ConnectionRoot {
    ConnCore(Properties info, String url) throws SQLException {
        super();
    }
}
