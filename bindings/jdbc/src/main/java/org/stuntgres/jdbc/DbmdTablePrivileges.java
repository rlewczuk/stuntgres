package org.stuntgres.jdbc;

/** Owned by JDBC-DBMD-20A-TABLE-PRIVILEGES. */
abstract class DbmdTablePrivileges extends DbmdFunctionColumns {
    DbmdTablePrivileges(PgConnection connection) {
        super(connection);
    }
}
