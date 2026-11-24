package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Owned by BATCH-02-PREPARED. */
abstract class PsBatch extends PsObjectSetters {
    PsBatch(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }
}
