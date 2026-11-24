package org.stuntgres.jdbc;

/** Owned by RS-05-DATETIME-GETTERS. */
abstract class RsDateTimeGetters extends RsNumberGetters {
    RsDateTimeGetters(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
