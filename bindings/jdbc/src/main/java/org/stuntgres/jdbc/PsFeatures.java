package org.stuntgres.jdbc;

import java.sql.SQLException;

abstract class PsFeatures extends PsXml {
    PsFeatures(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }
}
