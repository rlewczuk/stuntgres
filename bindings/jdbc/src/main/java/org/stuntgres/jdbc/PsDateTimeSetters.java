package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Owned by PSTMT-03-DATETIME-SETTERS. */
abstract class PsDateTimeSetters extends PsBasicSetters {
    PsDateTimeSetters(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }
}
