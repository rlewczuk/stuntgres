package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CONN-03-TXN-OPTIONS. */
abstract class ConnTxnOptions extends ConnTxn {
    ConnTxnOptions(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
