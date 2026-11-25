package org.stuntgres.jdbc;

/** Owned by JDBC-DBMD-19A-FUNCTIONS. */
abstract class DbmdFunctions extends DbmdProcedureColumns {
    DbmdFunctions(PgConnection connection) {
        super(connection);
    }
}
