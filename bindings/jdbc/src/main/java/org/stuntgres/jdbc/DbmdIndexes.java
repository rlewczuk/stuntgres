package org.stuntgres.jdbc;

/** Owned by JDBC-DBMD-16-INDEXES. */
abstract class DbmdIndexes extends DbmdForeignKeys {
    DbmdIndexes(PgConnection connection) {
        super(connection);
    }
}
