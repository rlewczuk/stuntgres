package org.stuntgres.jdbc;

/** Owned by STMT-04-CANCEL. */
abstract class StmtCancel extends StmtLimits {
    StmtCancel(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }
}
