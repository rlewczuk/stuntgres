package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Owned by PSTMT-04-STREAM-SETTERS. */
abstract class PsStreamSetters extends PsDateTimeSetters {
    PsStreamSetters(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }
}
