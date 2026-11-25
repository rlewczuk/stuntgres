package org.stuntgres.jdbc;

/** Owned by JDBC-DBMD-21-UDT. */
abstract class DbmdUdt extends DbmdColumnPrivileges {
    DbmdUdt(PgConnection connection) {
        super(connection);
    }
}
