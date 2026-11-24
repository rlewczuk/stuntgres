package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CONN-02-TXN. */
abstract class ConnTxn extends ConnOwnSql {
    ConnTxn(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
