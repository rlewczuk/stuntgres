package org.stuntgres.jdbc;

/** Owned by RS-04-NUMBER-GETTERS. */
abstract class RsNumberGetters extends RsTextGetters {
    RsNumberGetters(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
