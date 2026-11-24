package org.stuntgres.jdbc;

/** Owned by UPD-03A-UPDATE-DELETE. */
abstract class RsUpdRows extends RsUpdValues {
    RsUpdRows(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
