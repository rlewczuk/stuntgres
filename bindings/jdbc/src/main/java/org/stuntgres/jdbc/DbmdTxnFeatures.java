package org.stuntgres.jdbc;

/** Owned by JDBC-DBMD-02B-TXN-FEATURES. */
abstract class DbmdTxnFeatures extends DbmdSqlFeatures {
    DbmdTxnFeatures(PgConnection connection) {
        super(connection);
    }
}
