package org.stuntgres.jdbc;

/** Owned by JDBC-DESIGN-FEATURES. */
abstract class StmtFeatures extends StmtExtensions {
    StmtFeatures(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }
}
