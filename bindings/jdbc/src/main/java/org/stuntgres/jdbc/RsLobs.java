package org.stuntgres.jdbc;

/** Owned by LOB-03C-JDBC. */
abstract class RsLobs extends RsReadOnlyUpdates {
    RsLobs(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
