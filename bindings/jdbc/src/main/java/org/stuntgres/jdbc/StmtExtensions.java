package org.stuntgres.jdbc;

/** Owned by STMT-05-EXTENSIONS. */
abstract class StmtExtensions extends StmtKeys {
    StmtExtensions(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }
}
