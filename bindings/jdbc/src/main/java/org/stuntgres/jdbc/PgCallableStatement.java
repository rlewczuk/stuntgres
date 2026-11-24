package org.stuntgres.jdbc;

import java.sql.CallableStatement;
import java.sql.SQLException;
import org.stuntgres.core.CallEscape;

/** Stuntgres implementation of a JDBC callable statement. */
public class PgCallableStatement extends CallObjectGetters implements CallableStatement {
    PgCallableStatement(PgConnection connection, CallEscape call, int type, int concurrency,
            int holdability) throws SQLException {
        super(connection, call, type, concurrency, holdability);
    }
}
