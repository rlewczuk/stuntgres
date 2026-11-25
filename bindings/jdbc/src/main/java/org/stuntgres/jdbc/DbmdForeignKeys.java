package org.stuntgres.jdbc;

/** Owned by JDBC-DBMD-15-FOREIGN-KEYS. */
abstract class DbmdForeignKeys extends DbmdKeys {
    DbmdForeignKeys(PgConnection connection) {
        super(connection);
    }
}
