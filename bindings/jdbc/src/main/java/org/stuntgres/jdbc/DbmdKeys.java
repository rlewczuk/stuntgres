package org.stuntgres.jdbc;

/** Owned by JDBC-DBMD-14-PRIMARY-KEYS. */
abstract class DbmdKeys extends DbmdColumns {
    DbmdKeys(PgConnection connection) {
        super(connection);
    }
}
