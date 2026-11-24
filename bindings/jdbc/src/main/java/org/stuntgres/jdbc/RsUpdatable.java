package org.stuntgres.jdbc;

/** Owned by UPD-01-ANALYSIS. */
abstract class RsUpdatable extends RsRefCursor {
    RsUpdatable(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
