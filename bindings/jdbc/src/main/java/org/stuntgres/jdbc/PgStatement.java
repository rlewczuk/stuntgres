package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.sql.Statement;
import org.stuntgres.PGStatement;

/** Stuntgres implementation of a JDBC statement. */
public class PgStatement extends StmtFeatures implements Statement, PGStatement {
    PgStatement(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }

    @Override
    public void setLargeMaxRows(long arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "setLargeMaxRows(long)");
    }

    @Override
    public long getLargeMaxRows() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getLargeMaxRows()");
    }
}
