package org.stuntgres.jdbc;

/** Owned by BATCH-01-STATEMENT. */
abstract class StmtBatch extends StmtCancel {
    StmtBatch(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }
}
