package org.stuntgres.jdbc;

/** Owned by JDBC-DBMD-20B-COLUMN-PRIVILEGES. */
abstract class DbmdColumnPrivileges extends DbmdTablePrivileges {
    DbmdColumnPrivileges(PgConnection connection) {
        super(connection);
    }
}
