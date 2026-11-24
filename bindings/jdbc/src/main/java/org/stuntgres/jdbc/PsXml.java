package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Owned by XML-03-JDBC. */
abstract class PsXml extends PsLobs {
    PsXml(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }
}
