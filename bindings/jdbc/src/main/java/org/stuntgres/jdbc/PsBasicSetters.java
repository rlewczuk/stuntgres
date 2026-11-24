package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Owned by PSTMT-02-BASIC-SETTERS. */
abstract class PsBasicSetters extends PsCore {
    PsBasicSetters(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }
}
