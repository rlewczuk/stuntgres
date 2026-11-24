package org.stuntgres.jdbc;

/** Owned by RS-06-OBJECT-GETTERS. */
abstract class RsObjectGetters extends RsDateTimeGetters {
    RsObjectGetters(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
