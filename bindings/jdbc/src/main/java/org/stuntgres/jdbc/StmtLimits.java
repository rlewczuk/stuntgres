package org.stuntgres.jdbc;

/** Owned by STMT-03-LIMITS. */
abstract class StmtLimits extends StmtResults {
    StmtLimits(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }
}
