package org.stuntgres.jdbc;

/** Owned by RS-01A-FORWARD. */
abstract class RsCore extends ResultSetRoot {
    RsCore(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super();
    }
}
