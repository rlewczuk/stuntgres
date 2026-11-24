package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CONN-04A-SAVEPOINT. */
abstract class ConnSavepoints extends ConnTxnOptions {
    ConnSavepoints(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
