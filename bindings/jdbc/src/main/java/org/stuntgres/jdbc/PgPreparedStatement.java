package org.stuntgres.jdbc;

import java.sql.PreparedStatement;
import java.sql.SQLException;

/** Stuntgres implementation of a JDBC prepared statement. */
public class PgPreparedStatement extends PsFeatures implements PreparedStatement {
    PgPreparedStatement(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }
}
