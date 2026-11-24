package org.stuntgres.jdbc;

/** Owned by UPD-03B-INSERT. */
abstract class RsUpdInsert extends RsUpdRows {
    RsUpdInsert(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
