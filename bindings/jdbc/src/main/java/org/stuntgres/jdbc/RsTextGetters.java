package org.stuntgres.jdbc;

/** Owned by RS-03-TEXT-GETTERS. */
abstract class RsTextGetters extends RsColumns {
    RsTextGetters(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
