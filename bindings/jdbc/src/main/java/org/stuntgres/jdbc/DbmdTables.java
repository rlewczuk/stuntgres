package org.stuntgres.jdbc;

/** Owned by JDBC-DBMD-12-TABLES. */
abstract class DbmdTables extends DbmdSchemas {
    DbmdTables(PgConnection connection) {
        super(connection);
    }
}
