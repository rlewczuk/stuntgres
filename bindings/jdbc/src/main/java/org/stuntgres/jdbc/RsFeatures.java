package org.stuntgres.jdbc;

/** Owned by JDBC-DESIGN-FEATURES. */
abstract class RsFeatures extends RsReadOnlyUpdates {
    RsFeatures(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
