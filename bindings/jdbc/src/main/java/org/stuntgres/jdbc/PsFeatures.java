package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Owned by JDBC-DESIGN-FEATURES. */
abstract class PsFeatures extends PsMetaData {
    PsFeatures(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }
}
