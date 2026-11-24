package org.stuntgres.jdbc;

/** Owned by RS-90-READONLY-UPDATES. */
abstract class RsReadOnlyUpdates extends RsObjectGetters {
    RsReadOnlyUpdates(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
