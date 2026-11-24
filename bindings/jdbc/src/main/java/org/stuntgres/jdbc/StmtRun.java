package org.stuntgres.jdbc;

/** Owned by STMT-01B-RUN. */
abstract class StmtRun extends StmtCore {
    StmtRun(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }
}
