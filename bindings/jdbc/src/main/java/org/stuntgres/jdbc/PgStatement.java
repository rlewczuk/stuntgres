package org.stuntgres.jdbc;

import java.sql.Statement;
import org.stuntgres.PGStatement;

/** Stuntgres implementation of a JDBC statement. */
public class PgStatement extends StmtFeatures implements Statement, PGStatement {
    PgStatement(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }
}
