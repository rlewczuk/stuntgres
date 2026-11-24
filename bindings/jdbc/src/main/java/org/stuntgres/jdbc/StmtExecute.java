package org.stuntgres.jdbc;

/** Owned by STMT-01C-QUERY-UPDATE. */
abstract class StmtExecute extends StmtRun {
    StmtExecute(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }
}
