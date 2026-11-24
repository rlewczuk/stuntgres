package org.stuntgres.jdbc;

import java.sql.ResultSet;

/** Stuntgres implementation of a JDBC result set. */
public final class PgResultSet extends RsFeatures implements ResultSet {
    PgResultSet(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
