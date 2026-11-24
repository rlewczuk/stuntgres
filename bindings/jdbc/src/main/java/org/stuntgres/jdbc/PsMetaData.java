package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Owned by PSTMT-90-METADATA. */
abstract class PsMetaData extends PsBatch {
    PsMetaData(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }
}
