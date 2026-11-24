package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Owned by PSTMT-05-OBJECT-SETTERS. */
abstract class PsObjectSetters extends PsStreamSetters {
    PsObjectSetters(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }
}
