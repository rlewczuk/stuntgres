package org.stuntgres.jdbc;

/** Owned by JDBC-DBMD-03-LIMITS. */
abstract class DbmdLimits extends DbmdTxnFeatures {
    DbmdLimits(PgConnection connection) {
        super(connection);
    }
}
