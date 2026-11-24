package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Owned by LOB-03C-JDBC. */
abstract class PsLobs extends PsMetaData {
    PsLobs(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }
}
