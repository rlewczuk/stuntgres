package org.stuntgres.jdbc;

/** Owned by STMT-02-RESULTS. */
abstract class StmtResults extends StmtExecute {
    StmtResults(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }
}
