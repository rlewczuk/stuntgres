package org.stuntgres.jdbc;

abstract class RsFeatures extends RsUpdInsert {
    RsFeatures(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
