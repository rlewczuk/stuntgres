package org.stuntgres.jdbc;

/** Owned by KEYS-01-GENERATED. */
abstract class StmtKeys extends StmtBatch {
    StmtKeys(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }
}
